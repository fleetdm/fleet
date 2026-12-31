package zerotouch

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	setupexperience "github.com/fleetdm/fleet/v4/orbit/pkg/setup_experience"
	"github.com/fleetdm/fleet/v4/orbit/pkg/windows/windowsmdm"
	"github.com/fleetdm/fleet/v4/pkg/retry"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeProcess struct {
	exited, stuck bool
	stopErr       error
}

func (p *fakeProcess) Exited() bool { return p.exited }
func (p *fakeProcess) Stop() error {
	if p.stopErr != nil {
		return p.stopErr
	}
	p.exited = !p.stuck
	return nil
}

type fakeSystem struct {
	// components is the sign-in screen components' directory, which StartBroker needs if set.
	components string
	// nameTakenHook runs at each NameTaken call, before the answer.
	nameTakenHook func(name string)
	// webViewHook runs at each WebViewRuntimeVersion call, before the answer.
	webViewHook func()
	noWebView   bool
	// webViewVersion is the WebView2 runtime's version, a current one if empty.
	webViewVersion   string
	inSetup          bool
	signInScreenUp   bool
	consoleUser      string
	accounts         map[string]bool
	enrollmentID     string
	installed        bool
	installedFrom    string
	installs         int
	removed          bool
	viewAccount      bool
	viewAccountGone  bool
	deleteViewErr    error
	shiftF10Allowed  bool
	shiftF10Err      error
	brokers          []*fakeProcess
	prewarms         int
	webViewStarts    int
	webViewStarted   *fakeProcess
	webViewStartErr  error
	bindCalls        int
	bindErr          error
	installErr       error
	removeErr        error
	setupInProgressE error
	emulated         bool
	emulatedErr      error
	resetPending     bool
	resetPendingErr  error
	resetArmed       bool
	resetArmedErr    error
	keptUser         bool
	keptUserErr      error
	// noSignInAccount is a device that nobody could sign in to without zero-touch, and signInAccountErr fails that check.
	noSignInAccount  bool
	signInAccountErr error
	prepareViewErr   error
	// prewarmRunning keeps the prewarm running until the test sets it to exited.
	prewarmRunning bool
	prewarm        *fakeProcess

	// The account from unattend.xml.
	setupAccount            bool
	setupAccountPasswordErr error
	setupAccountDeleteErr   error
	// setupAccountEvents records each change to the setup account, in order.
	setupAccountEvents []string
	// accountExistsErr fails the checks for the setup account and the view's account.
	accountExistsErr error

	// bindMovesNothing makes the move of the enrollment succeed without moving it, and enrollmentErr fails the check for its account.
	bindMovesNothing bool
	// enrollmentAsKeptUser is an enrollment that belongs to an account a reset kept.
	enrollmentAsKeptUser bool
	enrollmentErr        error

	// mdmEnrollErr fails the MDM enrollment as SYSTEM, which was asked for mdmEnrollCalls times, last with mdmEnrollArgs.
	mdmEnrollErr   error
	mdmEnrollCalls int
	mdmEnrollArgs  windowsmdm.EnrollmentArgs
	// mdmAttemptPending is an enrollment attempt that was cut off, whose enrollment Windows may still finish. mdmResolveErr fails
	// resolving it, and mdmResolves counts the tries.
	mdmAttemptPending bool
	mdmResolveErr     error
	mdmResolves       int
	// mdmEnrollments are the MDM enrollments started as the setup account, which fail to start with mdmEnrollStartErr.
	mdmEnrollments    []*fakeProcess
	mdmEnrollStartErr error
	// enrollmentAsSetupAccount is set while the MDM enrollment belongs to the setup account.
	enrollmentAsSetupAccount bool

	// setupUnknownChecks is how many of the first SetupInProgress calls fail, and setupChecks counts the calls.
	setupUnknownChecks int
	setupChecks        int

	reloads int
	// reloadResults are the results of the next sign-in screen checks, in order. Then the sign-in screen is ready.
	reloadResults []reloadResult

	// awake is set while the runner keeps the computer awake, and awakeLimits are the limits it asked for.
	awake       bool
	awakeLimits []time.Duration
}

func (s *fakeSystem) KeepAwake(limit time.Duration) func() {
	s.awake, s.awakeLimits = true, append(s.awakeLimits, limit)
	return func() { s.awake = false }
}

func (s *fakeSystem) SetupInProgress() (bool, error) {
	s.setupChecks++
	if s.setupChecks <= s.setupUnknownChecks {
		return false, errors.New("NetUserGetInfo defaultuser0: not ready")
	}
	return s.inSetup, s.setupInProgressE
}
func (s *fakeSystem) RunsEmulated() (bool, error) { return s.emulated, s.emulatedErr }
func (s *fakeSystem) ResetPending() (bool, error) { return s.resetPending, s.resetPendingErr }
func (s *fakeSystem) ResetArmed() (bool, error) {
	return s.resetArmed || s.resetPending, s.resetArmedErr
}
func (s *fakeSystem) KeptUser() (bool, error) { return s.keptUser, s.keptUserErr }
func (s *fakeSystem) SignInScreenUp() bool    { return s.signInScreenUp }
func (s *fakeSystem) ConsoleUser() string     { return s.consoleUser }
func (s *fakeSystem) InstallCredentialProvider(componentsDir, dir string) error {
	if s.installErr != nil {
		return s.installErr
	}
	s.installed, s.installedFrom = true, componentsDir
	s.installs++
	return nil
}

type reloadResult struct {
	check SignInScreenCheck
	err   error
}

func (s *fakeSystem) ReloadSignInScreen() (SignInScreenCheck, error) {
	s.reloads++
	if len(s.reloadResults) == 0 {
		return SignInScreenReady, nil
	}
	r := s.reloadResults[0]
	s.reloadResults = s.reloadResults[1:]
	return r.check, r.err
}

func (s *fakeSystem) RemoveCredentialProvider() error {
	if s.removeErr != nil {
		return s.removeErr
	}
	s.installed, s.removed = false, true
	return nil
}
func (s *fakeSystem) PrepareViewAccount() error {
	if s.prepareViewErr != nil {
		return s.prepareViewErr
	}
	s.viewAccount = true
	return nil
}
func (s *fakeSystem) DeleteViewAccount() error {
	if s.deleteViewErr != nil {
		return s.deleteViewErr
	}
	s.viewAccount, s.viewAccountGone = false, true
	return nil
}

func (s *fakeSystem) StartWebViewInstall() (Process, error) {
	s.webViewStarts++
	if s.webViewStartErr != nil {
		return nil, s.webViewStartErr
	}
	s.webViewStarted = &fakeProcess{}
	return s.webViewStarted, nil
}

func (s *fakeSystem) ViewAccountExists() (bool, error) {
	return s.viewAccount && s.accountExistsErr == nil, s.accountExistsErr
}

func (s *fakeSystem) StartBroker(prewarm bool) (Process, error) {
	// As on Windows, where the broker gets the view's path from the components.
	if s.components != "" {
		if _, err := os.Stat(s.components); err != nil {
			return nil, err
		}
	}
	p := &fakeProcess{exited: prewarm && !s.prewarmRunning}
	if prewarm {
		s.prewarms++
		s.prewarm = p
	} else {
		s.brokers = append(s.brokers, p)
	}
	return p, nil
}
func (s *fakeSystem) NameTaken(name string) (bool, error) {
	if s.nameTakenHook != nil {
		s.nameTakenHook(name)
	}
	return s.accounts[name], nil
}
func (s *fakeSystem) SignInAccountExists() (bool, error) {
	return !s.noSignInAccount, s.signInAccountErr
}

func (s *fakeSystem) BindMDMEnrollmentToSystem() (string, error) {
	s.bindCalls++
	if s.bindErr != nil {
		return "", s.bindErr
	}
	if s.bindMovesNothing {
		return "", nil
	}
	if s.enrollmentAsSetupAccount {
		s.enrollmentAsSetupAccount = false
		s.setupAccountEvents = append(s.setupAccountEvents, "enrollment moved")
	}
	if s.enrollmentAsKeptUser {
		s.enrollmentAsKeptUser = false
		s.setupAccountEvents = append(s.setupAccountEvents, "kept account's enrollment moved")
	}
	return s.enrollmentID, nil
}

func (s *fakeSystem) EnrollMDM(args windowsmdm.EnrollmentArgs) error {
	s.mdmEnrollCalls++
	s.mdmEnrollArgs = args
	return s.mdmEnrollErr
}

func (s *fakeSystem) ResolveInterruptedMDMEnrollAttempt(string) (bool, error) {
	s.mdmResolves++
	return s.mdmAttemptPending, s.mdmResolveErr
}

func (s *fakeSystem) EnrollMDMAsSetupAccount(args windowsmdm.EnrollmentArgs) (Process, error) {
	if s.mdmEnrollStartErr != nil {
		return nil, s.mdmEnrollStartErr
	}
	s.mdmEnrollArgs = args
	p := &fakeProcess{}
	s.mdmEnrollments = append(s.mdmEnrollments, p)
	return p, nil
}

func (s *fakeSystem) FleetMDMEnrollment() (enrolled, asSetupAccount bool, err error) {
	return s.enrollmentID != "", s.enrollmentAsSetupAccount, s.enrollmentErr
}

func (s *fakeSystem) MDMEnrollmentOnSystem() (bool, error) {
	return s.enrollmentID != "" && !s.enrollmentAsSetupAccount && !s.enrollmentAsKeptUser, s.enrollmentErr
}
func (s *fakeSystem) AllowShiftF10() error {
	if s.shiftF10Err != nil {
		return s.shiftF10Err
	}
	s.shiftF10Allowed = true
	return nil
}

func (s *fakeSystem) ChangeSetupAccountPassword() (bool, error) {
	if s.setupAccountPasswordErr != nil {
		return false, s.setupAccountPasswordErr
	}
	if !s.setupAccount {
		return false, nil
	}
	s.setupAccountEvents = append(s.setupAccountEvents, "password")
	return true, nil
}

func (s *fakeSystem) DeleteSetupAccount() error {
	if s.inSetup {
		s.setupAccountEvents = append(s.setupAccountEvents, "deleted during windows setup")
	}
	if s.setupAccountDeleteErr != nil {
		return s.setupAccountDeleteErr
	}
	if s.setupAccount {
		s.setupAccount = false
		s.setupAccountEvents = append(s.setupAccountEvents, "deleted")
	}
	return nil
}

func (s *fakeSystem) SetupAccountExists() (bool, error) {
	return s.setupAccount && s.accountExistsErr == nil, s.accountExistsErr
}

func (s *fakeSystem) setupAccountPasswordChanges() int {
	n := 0
	for _, e := range s.setupAccountEvents {
		if e == "password" {
			n++
		}
	}
	return n
}

type fakeClient struct {
	initCalls int
	status    *fleet.SetupExperienceStatusPayload
	statusErr error
	// initErr fails the start of the setup experience.
	initErr error
	results []fleet.WindowsZeroTouchStatus
	// accountReports are the SIDs reported for the MDM enrollment, including the reports that failed with accountReportErr.
	accountReports   []string
	accountReportErr error
	// resultErr fails result reports, which are still recorded in results.
	resultErr error
}

func (c *fakeClient) InitiateSetupExperience() (fleet.SetupExperienceInitResult, error) {
	c.initCalls++
	return fleet.SetupExperienceInitResult{Enabled: true}, c.initErr
}

func (c *fakeClient) GetSetupExperienceStatus(bool) (*fleet.SetupExperienceStatusPayload, error) {
	return c.status, c.statusErr
}

// statusError is an HTTP error from Fleet, as the orbit client returns it.
type statusError int

func (e statusError) Error() string   { return fmt.Sprintf("status %d", int(e)) }
func (e statusError) StatusCode() int { return int(e) }

func (c *fakeClient) ReportWindowsMDMEnrollmentAccount(sid string) error {
	c.accountReports = append(c.accountReports, sid)
	return c.accountReportErr
}
func (c *fakeClient) ReportWindowsZeroTouchResult(status fleet.WindowsZeroTouchStatus) error {
	c.results = append(c.results, status)
	return c.resultErr
}

type harness struct {
	t          *testing.T
	root       string
	components string
	sys        *fakeSystem
	client     *fakeClient
	runner     *Runner
	now        time.Time
	restarts   int
	// restartsAfterHold counts zero-touch asking for fleetd's restart once updates are no longer held.
	restartsAfterHold int
	// componentsRemoved counts the removals of the downloaded sign-in screen components, which fail with componentsRemoveErr.
	componentsRemoved   int
	componentsRemoveErr error
	setupPageErr        error
	// checkForUpdates is fleetd's update check.
	checkForUpdates func() (bool, error)
}

func (s *fakeSystem) WebViewRuntimeVersion() string {
	if s.webViewHook != nil {
		s.webViewHook()
	}
	switch {
	case s.noWebView:
		return ""
	case s.webViewVersion != "":
		return s.webViewVersion
	}
	return "131.0.2903.70"
}

func newHarness(t *testing.T) *harness {
	// The fake broker doesn't exit on its own when setup ends.
	exitWait := brokerExitWait
	brokerExitWait = 0
	t.Cleanup(func() { brokerExitWait = exitWait })
	root := t.TempDir()
	components := filepath.Join(root, "bin", "windows-sign-in")
	sys := &fakeSystem{inSetup: true, accounts: map[string]bool{}, setupAccount: true, components: components}
	active, err := Decide(root, true, sys)
	require.NoError(t, err)
	require.True(t, active)
	h := &harness{t: t, root: root, components: components, sys: sys, client: &fakeClient{}, now: time.Now()}
	h.runner = h.mustNewRunner()
	return h
}

// mustNewRunner is newRunner for a device where zero-touch is still active, which NewRunner returns nil for otherwise.
func (h *harness) mustNewRunner() *Runner {
	r := h.newRunner()
	require.NotNil(h.t, r)
	return r
}

func (h *harness) newRunner() *Runner {
	r, err := NewRunner(Options{
		RootDir:  h.root,
		FleetURL: "https://fleet.example.com",
		ComponentsDir: func() (string, error) {
			if _, err := os.Stat(h.components); err != nil {
				return "", err
			}
			return h.components, nil
		},
		SetupPageURL: func() (string, error) {
			if h.setupPageErr != nil {
				return "", h.setupPageErr
			}
			return "https://fleet.example.com/device/token?setup_only=1", nil
		},
		Restart:          func(string) { h.restarts++ },
		CheckForUpdates:  h.checkForUpdates,
		RestartAfterHold: func() { h.restartsAfterHold++ },
		RemoveDownloadedComponents: func() error {
			if h.componentsRemoveErr != nil {
				return h.componentsRemoveErr
			}
			h.componentsRemoved++
			return nil
		},
	}, h.client, h.sys)
	require.NoError(h.t, err)
	return r
}

// step runs one step, with the status check interval behind it.
func (h *harness) step() bool {
	h.now = h.now.Add(statusCheckInterval)
	done, err := h.runner.step(h.now)
	require.NoError(h.t, err)
	return done
}

func (h *harness) config(cfg *fleet.OrbitWindowsZeroTouch) {
	require.NoError(h.t, h.runner.Run(&fleet.OrbitConfig{WindowsZeroTouch: cfg}))
}

func (h *harness) phase() Phase {
	st, err := readState(filepath.Join(h.root, dirName))
	require.NoError(h.t, err)
	return st.Phase
}

func (h *harness) signInState() SignInState {
	var st SignInState
	b, err := os.ReadFile(filepath.Join(h.root, dirName, SignInStateFile))
	require.NoError(h.t, err)
	require.NoError(h.t, json.Unmarshal(b, &st))
	return st
}

func (h *harness) viewConfig() ViewConfig {
	var c ViewConfig
	b, err := os.ReadFile(filepath.Join(h.root, dirName, ViewDir, ViewConfigFile))
	require.NoError(h.t, err)
	require.NoError(h.t, json.Unmarshal(b, &c))
	return c
}

// breakOut does what the broker does when someone presses Ctrl+Shift+X.
func (h *harness) breakOut() {
	require.NoError(h.t, os.WriteFile(filepath.Join(h.root, dirName, BreakOutFile), nil, 0o600))
}

// held is Fleet holding the host for the sign-in, which every later status of this install comes after.
func (h *harness) held() {
	h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: "https://fleet.example.com/mdm/sso"})
	h.step()
}

func (h *harness) toSignIn() {
	require.NoError(h.t, os.MkdirAll(h.components, 0o700))
	h.step()
	require.True(h.t, h.sys.installed)
	require.Equal(h.t, h.components, h.sys.installedFrom)
	require.True(h.t, h.sys.viewAccount)
	require.Equal(h.t, 1, h.sys.prewarms)
	require.Equal(h.t, PhasePreparing, h.phase(), "still in Windows setup")
	require.Equal(h.t, PhasePreparing, h.signInState().Phase, "the password fields stay hidden")
	require.Zero(h.t, h.sys.reloads, "LogonUI isn't touched during Windows setup")

	h.sys.inSetup, h.sys.signInScreenUp = false, true
	h.step()
	require.Equal(h.t, PhaseSignIn, h.phase())
	require.Equal(h.t, 1, h.sys.reloads, "the sign-in screen is checked for the credential provider once it's up")
}

func TestDecide(t *testing.T) {
	t.Run("not requested", func(t *testing.T) {
		root := t.TempDir()
		sys := &fakeSystem{inSetup: true}
		active, err := Decide(root, false, sys)
		require.NoError(t, err)
		require.False(t, active)
		require.False(t, sys.shiftF10Allowed, "only the zero-touch package turns Shift+F10 off")
		r, err := NewRunner(Options{RootDir: root}, &fakeClient{}, &fakeSystem{})
		require.NoError(t, err)
		require.Nil(t, r)
	})

	t.Run("installed after windows setup", func(t *testing.T) {
		root := t.TempDir()
		sys := &fakeSystem{inSetup: false}
		active, err := Decide(root, true, sys)
		require.NoError(t, err)
		require.False(t, active)
		require.True(t, sys.shiftF10Allowed, "no zero-touch run will remove the package's Shift+F10 file")
		// The decision sticks, even if a later start sees Windows setup (it can't, but the flag could change).
		sys = &fakeSystem{inSetup: true}
		active, err = Decide(root, true, sys)
		require.NoError(t, err)
		require.False(t, active)
		require.True(t, sys.shiftF10Allowed, "removed at every start, in case it failed before")
	})

	t.Run("x64 package on an Arm device", func(t *testing.T) {
		root := t.TempDir()
		sys := &fakeSystem{inSetup: true, emulated: true}
		active, err := Decide(root, true, sys)
		require.NoError(t, err)
		require.False(t, active, "the sign-in screen can't load the x64 components")
		require.True(t, sys.shiftF10Allowed, "no zero-touch run will remove the package's Shift+F10 file")
	})

	t.Run("reset device installs after windows setup ended", func(t *testing.T) {
		active, err := Decide(t.TempDir(), true, &fakeSystem{resetPending: true})
		require.NoError(t, err)
		require.True(t, active)

		_, err = Decide(t.TempDir(), true, &fakeSystem{resetPendingErr: errors.New("access denied")})
		require.ErrorContains(t, err, "access denied")
		require.ErrorIs(t, err, errSetupUnknown)
	})

	t.Run("reset kept the device's accounts", func(t *testing.T) {
		for name, sys := range map[string]*fakeSystem{
			"in windows setup":         {inSetup: true, resetArmed: true, keptUser: true},
			"after windows setup ends": {resetPending: true, keptUser: true},
		} {
			t.Run(name, func(t *testing.T) {
				root := t.TempDir()
				active, err := Decide(root, true, sys)
				require.NoError(t, err)
				require.False(t, active)
				require.True(t, sys.shiftF10Allowed)
				r, err := NewRunner(Options{RootDir: root}, &fakeClient{}, sys)
				require.NoError(t, err)
				require.NotNil(t, r, "the setup account the reset's answer file creates must go")
				require.True(t, r.SignInScreenReleased())
				require.True(t, r.FleetWorkMayRun())
				require.False(t, r.AsksForHold())
				require.False(t, r.ComponentsNeeded())
			})
		}

		for name, sys := range map[string]*fakeSystem{
			"first deployment, image with accounts": {inSetup: true, keptUser: true},
			"reset check fails":                     {inSetup: true, keptUser: true, resetArmedErr: errors.New("denied")},
			"kept accounts check fails":             {inSetup: true, resetArmed: true, keptUserErr: errors.New("denied")},
		} {
			root := t.TempDir()
			active, err := Decide(root, true, sys)
			require.NoError(t, err, name)
			require.True(t, active, name)
			st, err := readState(filepath.Join(root, dirName))
			require.NoError(t, err, name)
			require.Equal(t, PhasePreparing, st.Phase, name)
			require.False(t, st.KeptUser, name)
		}
	})

	t.Run("processor check fails", func(t *testing.T) {
		active, err := Decide(t.TempDir(), true, &fakeSystem{inSetup: true, emulatedErr: errors.New("not found")})
		require.NoError(t, err)
		require.True(t, active)
	})

	t.Run("shift+f10 can't be allowed", func(t *testing.T) {
		root := t.TempDir()
		_, err := Decide(root, true, &fakeSystem{shiftF10Err: errors.New("access denied")})
		require.ErrorContains(t, err, "access denied")
		st, err := readState(filepath.Join(root, dirName))
		require.NoError(t, err)
		require.Equal(t, PhaseInactive, st.Phase, "the decision is kept, and the next start tries again")
	})

	t.Run("package reinstalled after a finished setup", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, writeJSON(filepath.Join(root, dirName, stateFile),
			State{Phase: PhaseDone, SetupAccountDeleted: true, Finished: true}))
		sys := &fakeSystem{}
		active, err := Decide(root, true, sys)
		require.NoError(t, err)
		require.False(t, active)
		require.True(t, sys.shiftF10Allowed, "the reinstalled package's Shift+F10 file goes")
	})

	t.Run("only a device zero-touch set up keeps the reset files", func(t *testing.T) {
		for _, c := range []struct {
			name string
			sys  *fakeSystem
			want bool
		}{
			{"in windows setup", &fakeSystem{inSetup: true}, true},
			{"after a reset", &fakeSystem{resetPending: true}, true},
			{"after a reset that kept accounts", &fakeSystem{resetPending: true, keptUser: true}, true},
			{"image with IT's accounts", &fakeSystem{inSetup: true, keptUser: true}, true},
			{"installed after windows setup", &fakeSystem{}, false},
			{"x64 package on Arm", &fakeSystem{inSetup: true, emulated: true}, false},
		} {
			root := t.TempDir()
			_, err := Decide(root, true, c.sys)
			require.NoError(t, err, c.name)
			setUp, known := SetUpWithZeroTouch(root)
			require.True(t, known, c.name)
			require.Equal(t, c.want, setUp, c.name)
		}
		for name, st := range map[string]State{
			"finished":    {Phase: PhaseDone, SetupAccountDeleted: true, Finished: true},
			"ended early": {Phase: PhaseDone},
		} {
			root := t.TempDir()
			require.NoError(t, writeJSON(filepath.Join(root, dirName, stateFile), st))
			setUp, known := SetUpWithZeroTouch(root)
			require.True(t, setUp && known, name)
		}
		root := t.TempDir()
		_, known := SetUpWithZeroTouch(root)
		require.False(t, known, "no decision yet")
		require.NoError(t, os.MkdirAll(filepath.Join(root, dirName), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, dirName, stateFile), []byte("{"), 0o600))
		_, known = SetUpWithZeroTouch(root)
		require.False(t, known, "unreadable state")
	})

	t.Run("windows setup check fails", func(t *testing.T) {
		_, err := Decide(t.TempDir(), true, &fakeSystem{setupInProgressE: errors.New("registry")})
		require.ErrorIs(t, err, errSetupUnknown)
	})

	t.Run("waits until windows knows whether its setup is in progress", func(t *testing.T) {
		for _, c := range []struct {
			name       string
			requested  bool
			wantChecks int
		}{
			{name: "zero-touch package", requested: true, wantChecks: 4},
			{name: "regular package never checks"},
		} {
			t.Run(c.name, func(t *testing.T) {
				sys := &fakeSystem{inSetup: true, setupUnknownChecks: 3}
				active, err := DecideWhenKnown(t.TempDir(), c.requested, sys, time.Millisecond, time.Hour, nil)
				require.NoError(t, err)
				require.Equal(t, c.requested, active)
				require.Equal(t, c.wantChecks, sys.setupChecks)
			})
		}
	})

	t.Run("goes on with zero-touch once the wait ends", func(t *testing.T) {
		const neverAnswers = 1 << 30
		for name, c := range map[string]struct {
			sys  *fakeSystem
			want bool
		}{
			"setup check fails":       {sys: &fakeSystem{setupUnknownChecks: neverAnswers}, want: true},
			"reset check fails":       {sys: &fakeSystem{resetPendingErr: errors.New("access denied")}, want: true},
			"reset kept the accounts": {sys: &fakeSystem{setupUnknownChecks: neverAnswers, resetArmed: true, keptUser: true}},
			"x64 package on arm":      {sys: &fakeSystem{setupUnknownChecks: neverAnswers, emulated: true}},
		} {
			t.Run(name, func(t *testing.T) {
				root := t.TempDir()
				active, err := DecideWhenKnown(root, true, c.sys, time.Hour, time.Millisecond, nil)
				require.NoError(t, err)
				require.Equal(t, c.want, active)
				_, known := SetUpWithZeroTouch(root)
				require.True(t, known, "the decision is saved, so a later start can't change it after enrolling")
			})
		}
	})

	t.Run("stops waiting when fleetd is told to stop", func(t *testing.T) {
		root := t.TempDir()
		stop := make(chan struct{})
		close(stop)
		_, err := DecideWhenKnown(root, true, &fakeSystem{inSetup: true, setupUnknownChecks: 1}, time.Hour, time.Hour, stop)
		require.ErrorIs(t, err, ErrStopped)
		_, known := SetUpWithZeroTouch(root)
		require.False(t, known, "nothing is decided, so the next start asks again")
	})

	t.Run("windows setup signals", func(t *testing.T) {
		lookupFails := errors.New("NetUserGetInfo defaultuser0: not ready")
		registryFails := errors.New("open key: access denied")
		answer := func(value bool, err error) func() (bool, error) {
			return func() (bool, error) { return value, err }
		}
		for _, c := range []struct {
			name           string
			imageState     string
			flagSet        bool
			flagsErr       error
			accountEnabled bool
			accountErr     error
			want           bool
			wantErr        error
		}{
			{name: "specialize, account lookup fails", flagSet: true, accountErr: lookupFails, want: true},
			{name: "oobe, flags clear", imageState: "IMAGE_STATE_COMPLETE", accountEnabled: true, want: true},
			{name: "flags clear, account lookup fails", imageState: "IMAGE_STATE_COMPLETE", accountErr: lookupFails, wantErr: lookupFails},
			{name: "setup ended", imageState: "IMAGE_STATE_COMPLETE"},
			{name: "flags unreadable, oobe account disabled", flagsErr: registryFails, wantErr: registryFails},
		} {
			t.Run(c.name, func(t *testing.T) {
				got, err := setupInProgress(c.imageState, answer(c.flagSet, c.flagsErr), answer(c.accountEnabled, c.accountErr))
				require.ErrorIs(t, err, c.wantErr)
				require.Equal(t, c.want, got)
			})
		}
	})

	t.Run("during windows setup", func(t *testing.T) {
		root := t.TempDir()
		sys := &fakeSystem{inSetup: true}
		active, err := Decide(root, true, sys)
		require.NoError(t, err)
		require.True(t, active)
		require.False(t, sys.shiftF10Allowed, "Shift+F10 stays off during windows setup")
		active, err = Decide(root, false, &fakeSystem{})
		require.NoError(t, err)
		require.True(t, active, "a started setup continues")
	})
}

func TestRunnerFullSetup(t *testing.T) {
	h := newHarness(t)

	// Components not downloaded yet: nothing is installed, and it's retried.
	_, err := h.runner.step(h.now)
	require.Error(t, err)
	require.False(t, h.sys.installed)

	h.toSignIn()
	require.Equal(t, 1, h.sys.installs, "installed once per run: installing again resets the view's access to its directory")
	h.step()
	require.Equal(t, 1, h.sys.reloads, "checked once per run")

	// Fleet's config isn't there yet: the view waits on Fleet's origin, and the gate is up.
	h.step()
	require.Equal(t, PhaseSignIn, h.signInState().Phase)
	require.Len(t, h.sys.brokers, 1)

	// The MDM enrollment shows up: it's moved to SYSTEM and Fleet is told once.
	h.sys.enrollmentID = "ENROLLMENT-1"
	h.config(&fleet.OrbitWindowsZeroTouch{
		Status:         fleet.WindowsZeroTouchAwaitingSignIn,
		SignInURL:      "https://fleet.example.com/mdm/sso?initiator=setup_experience&host_uuid=abc",
		AllowedOrigins: []string{"https://fleet.example.com", "https://idp.example.com"},
	})
	h.step()
	h.step()
	require.Equal(t, []string{fleet.WindowsSystemAccountSID}, h.client.accountReports)
	view := h.viewConfig()
	require.Equal(t, "https://fleet.example.com/mdm/sso?initiator=setup_experience&host_uuid=abc", view.URL)
	require.Equal(t, []string{"https://fleet.example.com", "https://idp.example.com"}, view.AllowedOrigins)
	require.Len(t, h.sys.brokers, 1, "a running view isn't started again")

	// The view crashed: it's started again, after a delay since it ran only briefly.
	h.sys.brokers[0].exited = true
	h.step()
	require.Len(t, h.sys.brokers, 1)
	require.Equal(t, brokerRetryMinDelay, h.runner.brokerDelay)
	h.runner.brokerNextStart = time.Time{}
	h.step()
	require.Len(t, h.sys.brokers, 2)

	// The end user signed in with the IdP. A local account with the same name exists, so another name is used.
	h.sys.accounts["jane.doe"] = true
	h.config(&fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "Jane.Doe@acme.example", FullName: "Jane Doe"},
	})
	h.step()
	require.Equal(t, PhaseSetup, h.phase())

	h.client.status = &fleet.SetupExperienceStatusPayload{Software: []*fleet.SetupExperienceStatusResult{
		{Name: "7-Zip", Status: fleet.SetupExperienceStatusRunning},
	}}
	h.step()
	h.step()
	require.Equal(t, 1, h.client.initCalls, "the setup experience starts once")
	require.Equal(t, "https://fleet.example.com/device/token?setup_only=1", h.viewConfig().URL)
	require.Equal(t, PhaseSetup, h.signInState().Phase)
	require.Equal(t, PhaseSetup, h.phase())
	exp, err := setupexperience.ReadSetupExperienceStatusFile(h.root)
	require.NoError(t, err)
	require.NotNil(t, exp, "fleetd's regular setup experience start must not run it again")
	require.NotNil(t, exp.TimeFinished)

	// Setup finished, with an optional install failed: the password step comes up.
	h.client.status = &fleet.SetupExperienceStatusPayload{Software: []*fleet.SetupExperienceStatusResult{
		{Name: "7-Zip", Status: fleet.SetupExperienceStatusSuccess},
		{Name: "Chrome", Status: fleet.SetupExperienceStatusFailure},
	}}
	h.step()
	require.Equal(t, PhaseReady, h.phase())
	h.step()
	require.True(t, h.viewConfig().Close)
	require.Equal(t, SignInState{Phase: PhaseReady, FullName: "Jane Doe", Username: "jane.doe2"}, h.signInState())

	// The view closes, and the broker stays through the password step for Ctrl+Shift+X. It's started again if it exits.
	h.step()
	require.Equal(t, PhaseReady, h.phase())
	require.Len(t, h.sys.brokers, 2)
	h.sys.brokers[1].exited = true
	h.step()
	h.runner.brokerNextStart = time.Time{}
	h.step()
	require.Len(t, h.sys.brokers, 3)

	// The end user chooses a password and signs in. The credential provider recorded the account it created.
	require.NoError(t, os.WriteFile(filepath.Join(h.root, dirName, AccountFile), []byte(`{"username":"jane.doe2"}`), 0o600))
	h.sys.consoleUser = `DESKTOP-1\jane.doe2`
	h.step()
	require.Equal(t, PhaseDone, h.phase())

	// A leftover that stays locked, a file or the view account's profile, doesn't hold back the completion report, and its
	// removal is retried.
	h.componentsRemoveErr = errors.New("file in use")
	h.sys.deleteViewErr = errors.New("profile in use")
	h.now = h.now.Add(statusCheckInterval)
	_, err = h.runner.step(h.now)
	require.Error(t, err)
	require.Equal(t, []fleet.WindowsZeroTouchStatus{fleet.WindowsZeroTouchCompleted}, h.client.results)
	require.True(t, h.sys.removed, "the sign-in screen is back to Windows' own before the report")
	require.False(t, h.sys.viewAccountGone)
	h.componentsRemoveErr, h.sys.deleteViewErr = nil, nil

	done := h.step()
	require.True(t, done)
	require.True(t, h.sys.removed)
	require.True(t, h.sys.viewAccountGone)
	require.True(t, h.sys.shiftF10Allowed)
	require.Equal(t, 1, h.componentsRemoved)
	require.NoDirExists(t, filepath.Join(h.root, dirName, ViewDir))
	require.NoFileExists(t, filepath.Join(h.root, dirName, AccountFile))
	require.Equal(t, []fleet.WindowsZeroTouchStatus{fleet.WindowsZeroTouchCompleted}, h.client.results)
	require.Equal(t, SignInState{Phase: PhaseDone}, h.signInState())
	require.Equal(t, []string{"password", "deleted"}, h.sys.setupAccountEvents)
	require.Len(t, h.client.accountReports, 1, "the enrollment is reported once")

	// Nothing is left for a later start.
	active, err := Decide(h.root, true, h.sys)
	require.NoError(t, err)
	require.False(t, active)
	require.Nil(t, h.newRunner())
	require.Zero(t, h.restarts, "zero-touch ran the setup experience itself")
}

// The view loads any new URL, so a link that changes only in its sign-in error mustn't send an end user who is signing in at the IdP
// back to the start. A new link, with a new sign-in token, still replaces it. The latest link is there for a view that can tell the end
// user is still on Fleet's page.
func TestRunnerSignInPageKeptWhenOnlyTheErrorChanges(t *testing.T) {
	h := newHarness(t)
	h.toSignIn()
	const first = "https://fleet.example.com/mdm/sso?host_uuid=abc&initiator=setup_experience&sign_in_token=one"
	const second = "https://fleet.example.com/mdm/sso?host_uuid=abc&initiator=setup_experience&sign_in_token=two"
	for _, tc := range []struct{ signInURL, wantViewURL string }{
		{signInURL: first + "&sign_in_error=idp_unavailable", wantViewURL: first + "&sign_in_error=idp_unavailable"},
		{signInURL: first, wantViewURL: first + "&sign_in_error=idp_unavailable"},
		{signInURL: first + "&sign_in_error=idp_not_configured", wantViewURL: first + "&sign_in_error=idp_unavailable"},
		{signInURL: second, wantViewURL: second},
	} {
		h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: tc.signInURL})
		h.step()
		require.Equal(t, tc.wantViewURL, h.viewConfig().URL, tc.signInURL)
		require.Equal(t, tc.signInURL, h.viewConfig().LatestURL)
	}
}

func TestRunnerSignInScreenCheck(t *testing.T) {
	failed := reloadResult{err: errors.New("access denied")}
	for _, tc := range []struct {
		name    string
		results []reloadResult
		// phases after each step once the sign-in screen is up.
		phases []Phase
		checks int
	}{
		{name: "ready", phases: []Phase{PhaseSignIn}, checks: 1},
		{
			name:    "reloaded: waits for the new sign-in screen",
			results: []reloadResult{{check: SignInScreenReloaded}},
			phases:  []Phase{PhasePreparing, PhaseSignIn},
			checks:  1,
		},
		{
			name:    "too recent to tell",
			results: []reloadResult{{check: SignInScreenStarting}, {check: SignInScreenStarting}},
			phases:  []Phase{PhasePreparing, PhasePreparing, PhaseSignIn},
			checks:  3,
		},
		{name: "fails once", results: []reloadResult{failed}, phases: []Phase{PhasePreparing, PhaseSignIn}, checks: 2},
		{
			name:    "can't tell, then fails: waits are bounded and the end user can still sign in",
			results: append(slices.Repeat([]reloadResult{{check: SignInScreenStarting}}, 5), slices.Repeat([]reloadResult{failed}, 10)...),
			phases:  append(slices.Repeat([]Phase{PhasePreparing}, signInScreenCheckMaxWaits-1), PhaseSignIn, PhaseSignIn),
			checks:  signInScreenCheckMaxWaits,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.sys.reloadResults = tc.results
			require.NoError(t, os.MkdirAll(h.components, 0o700))
			h.step()
			require.Equal(t, PhasePreparing, h.phase())
			require.Zero(t, h.sys.reloads, "LogonUI isn't touched during Windows setup")

			h.sys.inSetup, h.sys.signInScreenUp = false, true
			for i, want := range tc.phases {
				h.step()
				require.Equal(t, want, h.phase(), "step %d", i+1)
			}
			require.Equal(t, tc.checks, h.sys.reloads, "checked until it's settled, then never again")
		})
	}
}

func TestRunnerCanceled(t *testing.T) {
	const signInURL = "https://fleet.example.com/mdm/sso"
	h := newHarness(t)
	h.toSignIn()
	h.step()
	require.False(t, h.viewConfig().Waiting, "a view keeps its page until Fleet's first config, as after a fleetd restart")
	h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: signInURL})
	h.step()

	// Before the IdP sign-in, nobody could sign in without the gate, so it waits while Fleet holds the host with Windows MDM off
	// or without Premium, until both are back.
	h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchCanceled})
	h.step()
	require.Equal(t, PhaseSignIn, h.phase())
	require.Empty(t, h.viewConfig().URL, "the waiting page")
	require.True(t, h.viewConfig().Waiting)
	require.False(t, h.runner.SignInScreenReleased())
	h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: signInURL})
	h.step()
	require.Equal(t, signInURL, h.viewConfig().URL)

	// After it, Fleet sends canceled only to a host it holds again because IT deleted it. The end user's account doesn't exist
	// yet, so setup starts over at the waiting page.
	settingUp := &fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
	}
	h.config(settingUp)
	h.step()
	require.Equal(t, PhaseSetup, h.phase())
	h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchCanceled})
	h.step()
	require.Equal(t, PhaseSignIn, h.phase())
	h.step()
	require.Empty(t, h.viewConfig().URL, "the waiting page")
	require.True(t, h.viewConfig().Waiting)
	require.False(t, h.runner.SignInScreenReleased())
	h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: signInURL})
	h.step()
	require.Equal(t, signInURL, h.viewConfig().URL)

	// A host deleted after the sign-in that Fleet doesn't hold again can't go on, so setup ends.
	h.config(settingUp)
	h.step()
	require.Equal(t, PhaseSetup, h.phase())
	require.NoError(t, h.runner.Run(&fleet.OrbitConfig{}))
	h.step()
	require.Equal(t, PhaseDone, h.phase())
	require.True(t, h.viewConfig().Close)

	// The gate comes down. Fleet refuses SYSTEM from a host it doesn't hold, so fleetd doesn't wait for an MDM enrollment to
	// move.
	require.True(t, h.step())
	require.True(t, h.sys.removed)
	require.Equal(t, 1, h.componentsRemoved)
	require.NoDirExists(t, filepath.Join(h.root, dirName, ViewDir))
	require.Empty(t, h.client.results, "a setup that ended early isn't reported as completed")
	require.Equal(t, statusEndedEarly, h.signInState().Status)
	require.Empty(t, h.client.accountReports)
	require.Nil(t, h.newRunner())
}

func TestRunnerFleetDoesNotHoldHost(t *testing.T) {
	const signInURL = "https://fleet.example.com/mdm/sso"
	for _, tc := range []struct {
		name string
		tell func(h *harness)
		// After a hold, these statuses mean fleetd's saved state is behind Fleet's.
		beforeHoldOnly bool
	}{
		// The fleet doesn't have zero-touch on, or Fleet won't hold a host it already knows.
		{name: "config without zero-touch", tell: func(h *harness) { require.NoError(h.t, h.runner.Run(&fleet.OrbitConfig{})) }},
		// No config comes: Fleet only asks a host it doesn't hold for end user authentication.
		{name: "enrollment needs end user authentication", tell: func(h *harness) { h.runner.FleetWontHold() }},
		// A reimaged computer: Fleet keeps the earlier install's status, and sends it although it didn't hold this one.
		{name: "completed earlier install", beforeHoldOnly: true, tell: func(h *harness) {
			h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchCompleted})
		}},
		{name: "failed earlier install", beforeHoldOnly: true, tell: func(h *harness) {
			h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchFailed})
		}},
		// Also a hold Fleet canceled before fleetd saw it.
		{name: "canceled earlier install", beforeHoldOnly: true, tell: func(h *harness) {
			h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchCanceled})
		}},
		// The earlier install's end user signed in, and it never finished: Fleet holds the host again with that status.
		{name: "setting up earlier install", beforeHoldOnly: true, tell: func(h *harness) {
			h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchSettingUp,
				EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane", FullName: "Jane Doe"}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wait := func(t *testing.T) *harness {
				h := newHarness(t)
				h.toSignIn()
				h.step()
				require.False(t, h.runner.FleetWorkMayRun(), "no answer from Fleet yet")

				// The setup account is retired, so taking the gate down would leave nobody able to sign in.
				tc.tell(h)
				h.sys.enrollmentID = "ENROLLMENT-1"
				h.step()
				h.step()
				require.Equal(t, PhaseSignIn, h.phase())
				require.Empty(t, h.viewConfig().URL, "the waiting page")
				require.True(t, h.viewConfig().Waiting)
				require.Equal(t, statusWaiting, h.signInState().Status)
				require.False(t, h.runner.SignInScreenReleased())
				require.False(t, h.runner.FleetWorkMayRun(), "osquery enrolling first would keep Fleet from holding the host")
				require.False(t, h.sys.removed)
				require.Zero(t, h.sys.bindCalls, "Fleet would refuse the enrollment")
				require.Zero(t, h.restarts)
				return h
			}

			t.Run("during Windows setup", func(t *testing.T) {
				h := newHarness(t)
				require.NoError(t, os.MkdirAll(h.components, 0o700))
				h.sys.consoleUser = `DESKTOP-1\defaultuser0`
				h.step()
				tc.tell(h)
				h.step()
				require.Equal(t, PhasePreparing, h.phase())
				require.False(t, h.runner.SignInScreenReleased())
				require.False(t, h.sys.removed)
				h.sys.inSetup, h.sys.signInScreenUp, h.sys.consoleUser = false, true, ""
				h.step()
				h.step()
				require.Equal(t, PhaseSignIn, h.phase())
				require.Empty(t, h.viewConfig().URL, "the waiting page")
				require.True(t, h.viewConfig().Waiting)
			})

			t.Run("someone signed in during Windows setup", func(t *testing.T) {
				h := newHarness(t)
				require.NoError(t, os.MkdirAll(h.components, 0o700))
				h.step()
				// For example an Entra user after Autopilot: the device has an account without zero-touch.
				h.sys.inSetup, h.sys.consoleUser = false, `AzureAD\JaneDoe`
				tc.tell(h)
				h.step()
				require.Equal(t, PhaseDone, h.phase())
				require.True(t, h.runner.SignInScreenReleased())
				require.True(t, h.runner.FleetWorkMayRun())
				require.True(t, h.step())
				require.True(t, h.sys.removed)
			})

			t.Run("held, then deleted in Fleet", func(t *testing.T) {
				if tc.beforeHoldOnly {
					t.Skip("covered by TestRunnerSignInStatuses")
				}
				h := newHarness(t)
				h.toSignIn()
				h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: signInURL})
				h.step()
				require.Equal(t, signInURL, h.viewConfig().URL)
				tc.tell(h)
				h.step()
				require.Equal(t, PhaseSignIn, h.phase())
				require.Empty(t, h.viewConfig().URL, "a sign-in would fail for a host Fleet no longer holds")
				require.True(t, h.viewConfig().Waiting, "the view replaces the sign-in page it shows")
				require.False(t, h.runner.SignInScreenReleased())
			})

			t.Run("IT deletes the host", func(t *testing.T) {
				h := wait(t)
				// fleetd enrolls again and Fleet holds it.
				h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: signInURL})
				h.step()
				require.Equal(t, PhaseSignIn, h.phase())
				require.Equal(t, signInURL, h.viewConfig().URL)
				require.Equal(t, statusSignIn, h.signInState().Status)
				require.False(t, h.viewConfig().Waiting)
				require.True(t, h.runner.FleetWorkMayRun())
				require.True(t, h.mustNewRunner().FleetWorkMayRun(), "after a restart too")
			})

			t.Run("Ctrl+Shift+X", func(t *testing.T) {
				h := wait(t)
				h.breakOut()
				h.step()
				require.Equal(t, PhaseDone, h.phase())
				require.True(t, h.runner.SignInScreenReleased())
				require.True(t, h.runner.FleetWorkMayRun())
				require.True(t, h.step(), "finished without moving the enrollment, which Fleet would refuse")
				require.True(t, h.sys.removed)
				require.Empty(t, h.client.results)
				require.Zero(t, h.sys.bindCalls)
				require.Empty(t, h.client.accountReports)
				active, err := Decide(h.root, true, h.sys)
				require.NoError(t, err)
				require.False(t, active)
			})
		})
	}
}

func TestRunnerUnknownPhase(t *testing.T) {
	h := newHarness(t)
	h.toSignIn()

	// A newer fleetd saved a phase this one doesn't know, then fleetd was downgraded.
	st, err := readState(filepath.Join(h.root, dirName))
	require.NoError(t, err)
	st.Phase = "from_the_future"
	require.NoError(t, h.runner.writeState(st))
	h.runner = h.mustNewRunner()
	require.NotNil(t, h.runner)

	require.False(t, h.step())
	require.Equal(t, PhaseDone, h.phase())
	require.Equal(t, PhaseDone, h.signInState().Phase)
	h.step()
	require.True(t, h.sys.removed, "the gate comes down")
}

func TestRunnerUnreadableState(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state string
	}{
		{"cut short by a power loss", `{"phase":"sig`},
		{"no phase", `{"username":"jane"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.toSignIn()

			require.NoError(t, os.WriteFile(filepath.Join(h.root, dirName, stateFile), []byte(tc.state), 0o600))
			active, err := Decide(h.root, true, h.sys)
			require.NoError(t, err)
			require.False(t, active, "fleetd doesn't ask Fleet to hold the host again")
			h.runner = h.mustNewRunner()
			require.NotNil(t, h.runner, "but it takes the gate down")
			h.step()
			require.Equal(t, PhaseDone, h.phase())
			h.step()
			require.True(t, h.sys.removed)
		})
	}
}

func TestWebViewVersionUsable(t *testing.T) {
	for _, c := range []struct {
		version string
		usable  bool
	}{
		{"", false},
		{"0.0.0.0", false},
		{"113.0.1774.57", false},
		{"114.0.1823.31", false},
		{minWebViewVersion, true},
		{"114.0.1823.43", true},
		{"131.0.2903.70", true},
		{"114.0.1823", false},
		{"114.0.1823.32.1", false},
		{"114.0.x.32", false},
		{"114.0.-1.32", false},
	} {
		require.Equal(t, c.usable, webViewVersionUsable(c.version), c.version)
	}
	require.Equal(t, "131.0.2903.70", newestWebViewVersion([]string{"113.0.1774.57", "131.0.2903.70", "114.0.1823.32", "bad"}))
	require.Equal(t, "0.0.0.0", newestWebViewVersion([]string{"", "0.0.0.0"}))
	require.Empty(t, newestWebViewVersion(nil))
}

func TestRunnerWaitsForWebViewRuntime(t *testing.T) {
	t.Run("no time limit, also once Fleet holds the host", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			prepare func(s *fakeSystem)
		}{
			{name: "missing", prepare: func(s *fakeSystem) { s.noWebView = true }},
			{name: "too old", prepare: func(s *fakeSystem) { s.webViewVersion = "113.0.1774.57" }},
		} {
			h := newHarness(t)
			tc.prepare(h.sys)
			require.NoError(t, os.MkdirAll(h.components, 0o700))
			h.step()
			h.sys.inSetup, h.sys.signInScreenUp = false, true
			h.now = h.now.Add(time.Hour)
			h.step()
			h.held()
			h.now = h.now.Add(24 * time.Hour)
			h.step()
			require.Equal(t, PhasePreparing, h.phase(), tc.name)
			require.Equal(t, PhasePreparing, h.signInState().Phase, "the password fields stay hidden: %s", tc.name)
			require.True(t, h.sys.installed, "the gate is up: %s", tc.name)
			require.NotEmpty(t, h.sys.brokers, "Ctrl+Shift+X works: %s", tc.name)
			require.Equal(t, 1, h.sys.reloads, "LogonUI loads Fleet's tile during the wait: %s", tc.name)
			require.Zero(t, h.sys.prewarms, "no view without a usable runtime: %s", tc.name)
			require.False(t, h.runner.SignInScreenReleased(), tc.name)
		}
	})

	t.Run("fleetd installs the runtime once Fleet holds the host", func(t *testing.T) {
		h := newHarness(t)
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.webViewVersion = "100.0.1185.36"
		h.step()
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.step()
		require.Zero(t, h.sys.webViewStarts, "the network may not be up before Fleet holds the host")
		h.held()
		require.Equal(t, 1, h.sys.webViewStarts)
		h.now = h.now.Add(webViewInstallRetry)
		h.step()
		require.Equal(t, 1, h.sys.webViewStarts, "not while one runs")
		h.sys.webViewStarted.exited = true
		h.step()
		require.Equal(t, 1, h.sys.webViewStarts, "not right after an attempt that took longer than webViewInstallRetry")
		h.now = h.now.Add(webViewInstallRetry)
		h.step()
		require.Equal(t, 2, h.sys.webViewStarts, "again webViewInstallRetry after it exited, while the runtime is still too old")
		h.sys.webViewStarted.exited = true
		h.now = h.now.Add(webViewInstallRetry - time.Minute)
		h.step()
		require.Equal(t, 2, h.sys.webViewStarts, "not again before webViewInstallRetry")
		h.sys.webViewVersion = ""
		h.step()
		h.step()
		require.Equal(t, PhaseSignIn, h.phase())
		require.Equal(t, 1, h.sys.prewarms)
	})

	t.Run("a restart tries again at once", func(t *testing.T) {
		h := newHarness(t)
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.noWebView = true
		h.held()
		require.Equal(t, 1, h.sys.webViewStarts)
		h.runner = h.mustNewRunner()
		h.step()
		require.Equal(t, 2, h.sys.webViewStarts, "also before Fleet answers: it held the host")
	})

	t.Run("no install once Fleet no longer holds the host", func(t *testing.T) {
		h := newHarness(t)
		h.sys.noWebView = true
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.held()
		require.Equal(t, 1, h.sys.webViewStarts)
		h.sys.webViewStarted.exited = true
		h.runner.FleetWontHold()
		h.now = h.now.Add(webViewInstallRetry)
		h.step()
		require.Equal(t, PhasePreparing, h.phase())
		require.Equal(t, 1, h.sys.webViewStarts)
	})

	t.Run("an install that doesn't start is tried again later", func(t *testing.T) {
		h := newHarness(t)
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.noWebView = true
		h.sys.webViewStartErr = errors.New("access denied")
		h.held()
		h.step()
		require.Equal(t, 1, h.sys.webViewStarts, "not at every step")
		h.sys.webViewStartErr = nil
		h.now = h.now.Add(webViewInstallRetry)
		h.step()
		require.Equal(t, 2, h.sys.webViewStarts)
	})

	t.Run("Ctrl+Shift+X during the wait takes the gate down and stops the install", func(t *testing.T) {
		h := newHarness(t)
		h.sys.noWebView = true
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.held()
		h.step()
		require.Equal(t, PhasePreparing, h.phase())
		require.NotEmpty(t, h.sys.brokers)
		require.False(t, h.sys.webViewStarted.exited)
		bootstrapperDir := filepath.Join(h.root, dirName, webViewDir)
		require.NoError(t, os.MkdirAll(bootstrapperDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(bootstrapperDir, webViewBootstrapper), []byte("MZ"), 0o600))
		h.breakOut()
		h.sys.brokers[len(h.sys.brokers)-1].exited = true
		h.step()
		require.Equal(t, PhaseDone, h.phase())
		require.Equal(t, SignInState{Phase: PhaseDone, Status: statusBrokeOut}, h.signInState())
		h.step()
		require.True(t, h.sys.removed)
		require.True(t, h.sys.webViewStarted.exited, "nothing needs the runtime once zero-touch ends")
		require.NoDirExists(t, bootstrapperDir)
	})

	t.Run("a WebView2 install that doesn't stop doesn't hold up the end", func(t *testing.T) {
		h := newHarness(t)
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.noWebView = true
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.held()
		require.NotNil(t, h.sys.webViewStarted)
		h.sys.webViewStarted.stopErr = errors.New("the WebView2 install didn't stop")
		h.breakOut()
		h.sys.brokers[len(h.sys.brokers)-1].exited = true
		h.step()
		require.Equal(t, PhaseDone, h.phase())
		h.config(nil)
		require.True(t, h.step(), "finished")
	})

	t.Run("a bootstrapper folder that stays locked doesn't hold up the end", func(t *testing.T) {
		if os.Geteuid() == 0 || runtime.GOOS == "windows" {
			t.Skip("root, and anyone on Windows, can write a read-only directory")
		}
		h := newHarness(t)
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.noWebView = true
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.held()
		// As a bootstrapper started before a fleetd restart keeps it.
		locked := filepath.Join(h.root, dirName, webViewDir, "locked")
		require.NoError(t, os.MkdirAll(locked, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(locked, webViewBootstrapper), []byte("MZ"), 0o600))
		require.NoError(t, os.Chmod(locked, 0o500))       //nolint:gosec // a directory needs its execute bit
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) }) //nolint:gosec // a directory needs its execute bit
		h.breakOut()
		h.sys.brokers[len(h.sys.brokers)-1].exited = true
		h.step()
		require.Equal(t, PhaseDone, h.phase())
		h.config(nil)
		require.True(t, h.step(), "finished")
		require.DirExists(t, locked)

		require.NoError(t, os.Chmod(locked, 0o700)) //nolint:gosec // a directory needs its execute bit
		r, err := NewRunner(Options{RootDir: h.root}, h.client, h.sys)
		require.NoError(t, err)
		require.Nil(t, r)
		require.NoDirExists(t, filepath.Join(h.root, dirName, webViewDir), "a later fleetd start removes it")
	})

	t.Run("usable while waiting", func(t *testing.T) {
		h := newHarness(t)
		h.sys.noWebView = true
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.held()
		require.Zero(t, h.sys.prewarms)
		h.sys.noWebView = false
		h.step()
		require.Equal(t, 1, h.sys.prewarms)
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.step()
		require.Equal(t, PhaseSignIn, h.phase())
	})

	t.Run("a restart at the sign-in page waits for it again", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.held()
		h.sys.noWebView = true
		h.runner = h.mustNewRunner()
		h.held()
		h.step()
		require.Equal(t, PhasePreparing, h.phase())
		require.Equal(t, PhasePreparing, h.signInState().Phase, "the sign-in page is held back")
		require.False(t, h.runner.SignInScreenReleased())
		h.now = h.now.Add(24 * time.Hour)
		h.step()
		require.Equal(t, PhasePreparing, h.phase())
		h.sys.noWebView = false
		h.step()
		h.step()
		require.Equal(t, PhaseSignIn, h.phase())
	})

	t.Run("a restart at the sign-in page goes on once Fleet says the end user signed in", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			cfg   *fleet.OrbitWindowsZeroTouch
			phase Phase
		}{
			{name: "setting up", cfg: &fleet.OrbitWindowsZeroTouch{
				Status:  fleet.WindowsZeroTouchSettingUp,
				EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "bob@acme.example"},
			}, phase: PhaseSetup},
			{name: "completed", cfg: &fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchCompleted}, phase: PhaseDone},
			{name: "failed", cfg: &fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchFailed}, phase: PhaseDone},
			// The sign-in page is still to come, and needs the runtime.
			{name: "setting up without an end user", cfg: &fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchSettingUp},
				phase: PhasePreparing},
		} {
			h := newHarness(t)
			h.toSignIn()
			h.held()
			h.sys.noWebView = true
			h.runner = h.mustNewRunner()
			h.step()
			require.Equal(t, PhasePreparing, h.phase(), "before Fleet answers: %s", tc.name)
			h.config(tc.cfg)
			h.step()
			h.step()
			require.Equal(t, tc.phase, h.phase(), tc.name)
		}
	})

	t.Run("a restart at the sign-in page keeps Ctrl+Shift+X when preparing fails", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.held()
		for _, b := range h.sys.brokers {
			b.exited = true // ended by the reboot
		}
		brokers := len(h.sys.brokers)
		h.sys.noWebView = true
		h.sys.prepareViewErr = errors.New("view account: access denied")
		h.runner = h.mustNewRunner()
		h.held()
		_, err := h.runner.step(h.now)
		require.Error(t, err)
		require.Equal(t, PhasePreparing, h.phase())
		require.Equal(t, PhasePreparing, h.signInState().Phase, "the view stops")
		require.Len(t, h.sys.brokers, brokers+1)
		require.False(t, h.sys.brokers[brokers].exited, "Ctrl+Shift+X works while the gate stays up")
	})

	t.Run("a restart during the wait keeps Ctrl+Shift+X when preparing fails", func(t *testing.T) {
		h := newHarness(t)
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.noWebView = true
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.held()
		h.step()
		require.Equal(t, PhasePreparing, h.phase())
		require.True(t, h.sys.installed, "the gate is up while the sign-in page waits")
		for _, b := range h.sys.brokers {
			b.exited = true // ended by the reboot
		}
		brokers := len(h.sys.brokers)
		h.sys.prepareViewErr = errors.New("view account: access denied")
		h.runner = h.mustNewRunner()
		h.config(&fleet.OrbitWindowsZeroTouch{
			Status:    fleet.WindowsZeroTouchAwaitingSignIn,
			SignInURL: "https://fleet.example.com/mdm/sso",
		})
		_, err := h.runner.step(h.now)
		require.Error(t, err)
		require.Equal(t, PhasePreparing, h.phase())
		require.Len(t, h.sys.brokers, brokers+1)
		require.False(t, h.sys.brokers[brokers].exited, "Ctrl+Shift+X works while the gate stays up")
	})

	t.Run("a failed read later doesn't take the sign-in page away", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.held()
		h.sys.noWebView = true
		h.step()
		require.Equal(t, PhaseSignIn, h.phase())
		require.Equal(t, PhaseSignIn, h.signInState().Phase)
		require.False(t, h.runner.SignInScreenReleased())
	})
}

func TestRunnerResetKeptAccounts(t *testing.T) {
	t.Run("seen at the first start", func(t *testing.T) {
		root := t.TempDir()
		sys := &fakeSystem{inSetup: true, resetArmed: true, keptUser: true, setupAccount: true, accounts: map[string]bool{}}
		active, err := Decide(root, true, sys)
		require.NoError(t, err)
		require.False(t, active)
		h := &harness{t: t, root: root, sys: sys, client: &fakeClient{}, now: time.Now()}
		h.runner = h.newRunner()
		require.False(t, h.step())
		require.Equal(t, 1, sys.setupAccountPasswordChanges())
		require.Empty(t, sys.brokers)
		require.False(t, sys.installed)

		// Fleet's config doesn't change anything: it doesn't hold a device that never asked, and a hold from before the reset
		// isn't this one's.
		sys.enrollmentID = "ENROLLMENT-1"
		h.runner.FleetWontHold()
		require.False(t, h.step())
		h.config(&fleet.OrbitWindowsZeroTouch{
			Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: "https://fleet.example.com/mdm/sso",
		})
		require.False(t, h.step())
		h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchCanceled})
		require.False(t, h.step())
		require.Zero(t, sys.bindCalls, "the device's MDM enrollment is left as it is")
		require.Zero(t, h.restarts)
		st, err := readState(filepath.Join(root, dirName))
		require.NoError(t, err)
		require.Equal(t, PhaseInactive, st.Phase)

		sys.inSetup = false
		require.True(t, h.step())
		require.Equal(t, []string{"password", "deleted"}, sys.setupAccountEvents)
		require.Empty(t, h.client.results, "Fleet isn't told")
		require.Nil(t, h.newRunner())
	})

	t.Run("not checked again without a reset", func(t *testing.T) {
		h := newHarness(t)
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.keptUser = true
		h.sys.resetArmed = true // this start's answer file, written while prepare is retried
		h.step()
		st, err := readState(filepath.Join(h.root, dirName))
		require.NoError(t, err)
		require.Equal(t, PhasePreparing, st.Phase, "zero-touch goes on")
		require.False(t, st.KeptUser)
		require.True(t, h.sys.installed, "the gate is up")
		require.Zero(t, h.restarts)
	})

	t.Run("seen only before the gate goes up", func(t *testing.T) {
		h := newHarness(t)
		st := h.runner.state
		st.AfterReset = true
		require.NoError(t, writeJSON(filepath.Join(h.root, dirName, stateFile), st))
		h.runner = h.mustNewRunner()
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.keptUser = true
		h.sys.enrollmentID, h.sys.enrollmentAsKeptUser = "ENROLLMENT-K", true
		h.step()
		st, err := readState(filepath.Join(h.root, dirName))
		require.NoError(t, err)
		require.Equal(t, PhaseInactive, st.Phase)
		require.True(t, st.KeptUser)
		require.Zero(t, h.sys.bindCalls, "a kept account's enrollment stays as it is")
		require.Empty(t, h.client.accountReports)
		require.False(t, h.sys.installed, "no gate")
		require.True(t, h.runner.SignInScreenReleased())
		require.False(t, h.runner.AsksForHold())
		require.Equal(t, 1, h.restarts, "so fleetd's regular setup experience starts")

		bootstrapperDir := filepath.Join(h.root, dirName, webViewDir)
		require.NoError(t, os.MkdirAll(bootstrapperDir, 0o700))
		require.False(t, h.step())
		require.True(t, h.sys.shiftF10Allowed, "as for a device that doesn't run zero-touch")
		require.NoDirExists(t, bootstrapperDir)
		h.sys.inSetup = false
		require.True(t, h.step())
		require.False(t, h.sys.setupAccount)
	})

	t.Run("seen while the setup account's MDM enrollment runs", func(t *testing.T) {
		h := newHarness(t)
		st := h.runner.state
		st.AfterReset = true
		require.NoError(t, writeJSON(filepath.Join(h.root, dirName, stateFile), st))
		h.runner = h.mustNewRunner()
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.noWebView = true
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.held()
		h.sys.mdmEnrollErr = fmt.Errorf("RegisterDeviceWithManagement failed: %w", windowsmdm.ErrNoSignedInUser)
		args := windowsmdm.EnrollmentArgs{DiscoveryURL: "https://fleet.example.com/api/mdm/microsoft/discovery"}
		require.Error(t, h.runner.EnrollInMDM(args))
		h.step()
		require.Len(t, h.sys.mdmEnrollments, 1)

		h.sys.keptUser = true
		h.step()
		require.Equal(t, PhasePreparing, h.phase(), "not while the enrollment runs as the setup account")
		h.sys.enrollmentID, h.sys.enrollmentAsSetupAccount = "ENROLLMENT-1", true
		h.sys.mdmEnrollments[0].exited = true
		h.sys.bindErr = errors.New("access denied")
		h.step()
		require.Equal(t, PhasePreparing, h.phase(), "not while the enrollment still belongs to the setup account")
		require.Equal(t, []string{"password"}, h.sys.setupAccountEvents)
		h.sys.bindErr, h.sys.bindMovesNothing = nil, true
		h.step()
		require.Equal(t, PhasePreparing, h.phase(), "nor when the move left it there")
		h.config(nil)
		h.sys.bindMovesNothing = false
		h.client.accountReportErr = errors.New("offline")
		h.step()
		require.Equal(t, PhasePreparing, h.phase(), "nor before Fleet knows of the move: nothing tells it once zero-touch stopped")
		require.Equal(t, []string{"password", "enrollment moved"}, h.sys.setupAccountEvents)

		h.runner = h.mustNewRunner()
		h.now = h.now.Add(reportRetryMaxDelay)
		h.step()
		require.Equal(t, PhasePreparing, h.phase(), "a restart doesn't forget the move")
		h.client.accountReportErr = nil
		h.now = h.now.Add(reportRetryMaxDelay)
		h.step()
		require.Equal(t, PhaseInactive, h.phase(), "moved and reported also once Fleet no longer holds the host")
		require.Len(t, h.client.accountReports, 3)
		h.step()
		require.Equal(t, []string{"password", "enrollment moved", "deleted"}, h.sys.setupAccountEvents)
	})

	t.Run("a report of the move that doesn't go through holds zero-touch for at most an hour", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			then        func(h *harness)
			wantReports int
			// Not reported later either: a replaced enrollment, and one Fleet refused for an hour. Each stays saved as moved,
			// for a power loss that undoes the move.
			wantMoved, wantBound string
		}{
			{"Fleet takes it once it links the enrollment", func(h *harness) {
				h.client.accountReportErr = statusError(http.StatusBadRequest)
				h.now = h.now.Add(time.Minute)
				h.step()
				require.Equal(h.t, PhasePreparing, h.phase(), "a 400 can be Fleet still linking the enrollment to the host")
				h.client.accountReportErr = nil
			}, 3, "ENROLLMENT-1", "ENROLLMENT-1"},
			{"Fleet keeps refusing it", func(h *harness) {
				h.client.accountReportErr = statusError(http.StatusBadRequest)
				h.now = h.now.Add(keptReportGiveUp / 2)
				h.step()
				require.Equal(h.t, PhasePreparing, h.phase())
				h.now = h.now.Add(keptReportGiveUp/2 - reportRetryMaxDelay)
			}, 3, "ENROLLMENT-1", "ENROLLMENT-1"},
			{"a kept account's enrollment replaced it", func(h *harness) {
				h.client.accountReportErr = nil
				h.sys.enrollmentID, h.sys.enrollmentAsKeptUser = "ENROLLMENT-K", true
			}, 1, "ENROLLMENT-1", "ENROLLMENT-1"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := newHarness(t)
				st := h.runner.state
				st.AfterReset = true
				require.NoError(t, writeJSON(filepath.Join(h.root, dirName, stateFile), st))
				h.runner = h.mustNewRunner()
				require.NoError(t, os.MkdirAll(h.components, 0o700))
				h.sys.keptUser = true
				h.sys.enrollmentID, h.sys.enrollmentAsSetupAccount = "ENROLLMENT-1", true
				h.client.accountReportErr = statusError(http.StatusTooManyRequests)
				h.step()
				require.Equal(t, PhasePreparing, h.phase(), "a failed report holds")
				tc.then(h)
				h.now = h.now.Add(reportRetryMaxDelay)
				h.step()
				require.Equal(t, PhaseInactive, h.phase())
				require.Len(t, h.client.accountReports, tc.wantReports)
				require.NotContains(t, h.sys.setupAccountEvents, "kept account's enrollment moved")
				st, err := readState(filepath.Join(h.root, dirName))
				require.NoError(t, err)
				require.Equal(t, tc.wantMoved, st.MovedEnrollmentID)
				require.Equal(t, tc.wantBound, st.BoundEnrollmentID)
			})
		}
	})

	t.Run("a power loss that undoes the move once zero-touch stopped moves it again before the setup account goes", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			reportErr error
		}{
			{"Fleet took the report", nil},
			{"zero-touch gave up on the report", statusError(http.StatusBadRequest)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := newHarness(t)
				st := h.runner.state
				st.AfterReset = true
				require.NoError(t, writeJSON(filepath.Join(h.root, dirName, stateFile), st))
				h.runner = h.mustNewRunner()
				require.NoError(t, os.MkdirAll(h.components, 0o700))
				h.sys.keptUser = true
				h.sys.enrollmentID, h.sys.enrollmentAsSetupAccount = "ENROLLMENT-1", true
				h.client.accountReportErr = tc.reportErr
				h.step()
				if tc.reportErr != nil {
					h.now = h.now.Add(keptReportGiveUp)
					h.step()
				}
				require.Equal(t, PhaseInactive, h.phase())
				require.Equal(t, []string{"password", "enrollment moved"}, h.sys.setupAccountEvents)

				h.runner = h.mustNewRunner()
				h.sys.enrollmentAsSetupAccount = true
				h.sys.inSetup = false
				h.step()
				require.NotContains(t, h.sys.setupAccountEvents, "deleted")
				require.Equal(t, "enrollment moved", h.sys.setupAccountEvents[len(h.sys.setupAccountEvents)-1])
				h.step()
				require.Equal(t, "deleted", h.sys.setupAccountEvents[len(h.sys.setupAccountEvents)-1])
			})
		}
	})

	t.Run("seen once, holds when the check fails later", func(t *testing.T) {
		h := newHarness(t)
		st := h.runner.state
		st.AfterReset = true
		require.NoError(t, writeJSON(filepath.Join(h.root, dirName, stateFile), st))
		h.runner = h.mustNewRunner()
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.keptUser = true
		h.sys.enrollmentID, h.sys.enrollmentAsSetupAccount = "ENROLLMENT-1", true
		h.client.accountReportErr = errors.New("offline")
		h.step()
		require.Equal(t, PhasePreparing, h.phase())
		h.sys.keptUser, h.sys.keptUserErr = false, errors.New("profile list unreadable")
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.held()
		require.Equal(t, PhasePreparing, h.phase())
		require.False(t, h.sys.installed, "no zero-touch on a device whose accounts were kept")
		h.client.accountReportErr = nil
		h.now = h.now.Add(reportRetryMaxDelay)
		h.step()
		require.Equal(t, PhaseInactive, h.phase())
	})

	t.Run("seen after a restart with the gate up keeps Ctrl+Shift+X while the move fails", func(t *testing.T) {
		h := newHarness(t)
		st := h.runner.state
		st.AfterReset = true
		require.NoError(t, writeJSON(filepath.Join(h.root, dirName, stateFile), st))
		h.runner = h.mustNewRunner()
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.noWebView = true
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.held()
		h.step()
		require.True(t, h.sys.installed, "the gate is up while the sign-in page waits")
		for _, b := range h.sys.brokers {
			b.exited = true // ended by the reboot
		}
		brokers := len(h.sys.brokers)

		h.sys.keptUser = true
		h.sys.enrollmentID, h.sys.enrollmentAsSetupAccount = "ENROLLMENT-1", true
		h.sys.bindErr = errors.New("access denied")
		h.runner = h.mustNewRunner()
		h.held()
		h.step()
		require.Equal(t, PhasePreparing, h.phase())
		require.Len(t, h.sys.brokers, brokers+1)
		require.False(t, h.sys.brokers[brokers].exited, "Ctrl+Shift+X works while the gate stays up")

		// Ctrl+Shift+X ends zero-touch. The setup account stays until its enrollment moved, also once Fleet stops holding the host.
		h.breakOut()
		h.sys.brokers[brokers].exited = true
		h.step()
		require.Equal(t, PhaseDone, h.phase())
		h.config(nil)
		h.step()
		require.NotContains(t, h.sys.setupAccountEvents, "deleted")

		// An enrollment a kept account makes after that stays as it is, also after a restart.
		h.runner = h.mustNewRunner()
		h.sys.bindErr = nil
		h.sys.enrollmentID, h.sys.enrollmentAsSetupAccount, h.sys.enrollmentAsKeptUser = "ENROLLMENT-K", false, true
		h.step()
		require.True(t, h.step(), "nothing to wait for: a kept account's enrollment isn't moved")
		require.NotContains(t, h.sys.setupAccountEvents, "kept account's enrollment moved")
		require.Empty(t, h.client.accountReports)
	})

	t.Run("seen at the first start with the sign-in screen up starts no broker while the move fails", func(t *testing.T) {
		h := newHarness(t)
		st := h.runner.state
		st.AfterReset = true
		require.NoError(t, writeJSON(filepath.Join(h.root, dirName, stateFile), st))
		h.runner = h.mustNewRunner()
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.sys.keptUser = true
		h.sys.enrollmentID, h.sys.enrollmentAsSetupAccount = "ENROLLMENT-1", true
		h.sys.bindErr = errors.New("access denied")
		h.held()
		h.step()
		require.Equal(t, PhasePreparing, h.phase())
		require.False(t, h.sys.installed, "no gate")
		require.Empty(t, h.sys.brokers, "no Ctrl+Shift+X without a gate")
	})
}

func TestRunnerRequiredInstallFailed(t *testing.T) {
	h := newHarness(t)
	h.toSignIn()
	h.held()
	h.config(&fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "bob@acme.example"},
	})
	h.step()
	h.client.status = &fleet.SetupExperienceStatusPayload{
		RequireAllSoftware: true,
		Software: []*fleet.SetupExperienceStatusResult{
			{Name: "7-Zip", Status: fleet.SetupExperienceStatusFailure},
			{Name: "Chrome", Status: fleet.SetupExperienceStatusCancelled},
		},
	}
	h.client.resultErr = errors.New("fleet unreachable")
	h.step()
	require.Equal(t, PhaseSetupFailed, h.phase())
	require.Equal(t, PhaseSetupFailed, h.signInState().Phase)
	require.Empty(t, h.signInState().Username, "no password step")

	// Fleet is told, so it cancels the steps still pending, also when the first report didn't get through. Retries back off.
	failed := fleet.WindowsZeroTouchFailed
	h.step()
	require.Equal(t, []fleet.WindowsZeroTouchStatus{failed}, h.client.results)
	h.step()
	require.Equal(t, []fleet.WindowsZeroTouchStatus{failed}, h.client.results, "no retry before the delay")
	h.client.resultErr = nil
	h.step()
	h.step()
	require.Equal(t, []fleet.WindowsZeroTouchStatus{failed, failed}, h.client.results, "reported once it got through")

	// A restart resumes where it was, without reporting again.
	h.runner = h.mustNewRunner()
	h.step()
	require.Equal(t, PhaseSetupFailed, h.phase())
	require.Len(t, h.client.results, 2)

	// Fleet holds the host again while nobody can sign in: setup starts over at the waiting page.
	h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchCanceled})
	h.step()
	require.Equal(t, PhaseSignIn, h.phase())
	require.False(t, h.runner.SignInScreenReleased())
}

func TestKeptProfile(t *testing.T) {
	const machine = "S-1-5-21-1-2-3"
	accounts := map[string]struct {
		name    string
		enabled bool
	}{
		machine + "-1001": {"jane", true},
		machine + "-1002": {"old.user", false},
		machine + "-1003": {"_fleetsetup", true},
		machine + "-1004": {"_fleetsignin", true},
		machine + "-1005": {"defaultuser0", true},
		machine + "-1006": {"_fleetadmin", true},
		machine + "-1008": {"defaultuser100000", true},
		machine + "-1009": {"defaultuser.jane", true},
		machine + "-1010": {"defaultuser1", true},
		machine + "-1011": {"defaultuser99999", true},
		machine + "-1012": {"defaultuser100001", true},
		machine + "-1013": {"defaultuser0100000", true},
	}
	lookup := func(sid string) (string, bool, error) {
		a := accounts[sid]
		return a.name, a.enabled, nil
	}
	for sid, want := range map[string]bool{
		"S-1-5-18":                 false,
		"S-1-5-19":                 false,
		"S-1-12-1-11-22-33-44":     true,
		"S-1-12-1-11-22-33-44.bak": false,
		"S-1-5-21-9-9-9-1105":      true,
		machine + "-500":           false,
		machine + "-1001":          true,
		machine + "-1001.bak":      false,
		machine + "-1002":          false,
		machine + "-1003":          false,
		machine + "-1004":          false,
		machine + "-1005":          false,
		machine + "-1006":          true,
		machine + "-1007":          false,
		machine + "-1008":          false,
		machine + "-1009":          true,
		machine + "-1010":          true,
		machine + "-1011":          true,
		machine + "-1012":          false,
		machine + "-1013":          true,
		machine + "1-1001":         true,
		"S-1-5-21-1-2-30-1001":     true,
		machine + "-1001-extra":    false,
	} {
		got, err := keptProfile(sid, machine, lookup)
		require.NoError(t, err)
		require.Equal(t, want, got, sid)
	}

	_, err := keptProfile(machine+"-1001", machine, func(string) (string, bool, error) { return "", false, errors.New("rpc") })
	require.ErrorContains(t, err, "rpc")
}

func TestSignInAccount(t *testing.T) {
	for _, tc := range []struct {
		name    string
		account string
		rid     uint32
		enabled bool
		want    bool
	}{
		{name: "local account", account: "jane", rid: 1001, enabled: true, want: true},
		{name: "managed local admin", account: "_fleetadmin", rid: 1002, enabled: true, want: true},
		{name: "disabled account", account: "jane", rid: 1001},
		{name: "built-in administrator turned on", account: "Administrator", rid: 500, enabled: true, want: true},
		{name: "another built-in account", account: "Guest", rid: 501, enabled: true},
		{name: "setup account", account: SetupAccountName, rid: 1003, enabled: true},
		{name: "view account", account: ViewAccountName, rid: 1004, enabled: true},
		{name: "Windows setup's account", account: "defaultuser0", rid: 1000, enabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, signInAccount(tc.account, tc.rid, tc.enabled))
		})
	}
}

func TestUsernameFromIdPUsername(t *testing.T) {
	for in, want := range map[string]string{
		"jane.doe@acme.example":                "jane.doe",
		"Jane.Doe@Acme.Example":                "jane.doe",
		"bob":                                  "bob",
		"o'brien+fleet@acme.example":           "obrienfleet",
		"averyveryverylongusername@acme.com":   "averyveryverylonguse",
		"a.very.very.long.dotted.name@acme.co": "a.very.very.long.dot",
		"name.@acme.example":                   "name",
		"...@acme.example":                     "user",
		"ünïcödé@acme.example":                 "ncd",
	} {
		assert.Equal(t, want, UsernameFromIdPUsername(in), in)
	}
}

func TestFullNameFromIdPUsername(t *testing.T) {
	assert.Equal(t, "Jane Doe", FullNameFromIdPUsername("jane.doe@acme.example"))
	assert.Equal(t, "Bob", FullNameFromIdPUsername("bob"))
	assert.Equal(t, "Mary Ann Smith", FullNameFromIdPUsername("mary-ann_smith@acme.example"))
}

func TestSetupResult(t *testing.T) {
	result := func(requireAll bool, statuses ...fleet.SetupExperienceStatusResultStatus) setupResult {
		p := &fleet.SetupExperienceStatusPayload{RequireAllSoftware: requireAll}
		for _, s := range statuses {
			p.Software = append(p.Software, &fleet.SetupExperienceStatusResult{Status: s})
		}
		return SetupResult(p, time.Minute)
	}
	assert.Equal(t, setupFinished, SetupResult(nil, time.Minute))
	assert.Equal(t, setupFinished, result(false))
	assert.Equal(t, setupRunning, result(false, fleet.SetupExperienceStatusSuccess, fleet.SetupExperienceStatusPending))
	assert.Equal(t, setupRunning, result(true, fleet.SetupExperienceStatusFailure, fleet.SetupExperienceStatusRunning))
	assert.Equal(t, setupFinished, result(false, fleet.SetupExperienceStatusSuccess, fleet.SetupExperienceStatusFailure))
	assert.Equal(t, setupFailed, result(true, fleet.SetupExperienceStatusSuccess, fleet.SetupExperienceStatusFailure))
	assert.Equal(t, setupFinished, result(true, fleet.SetupExperienceStatusSuccess))

	t.Run("time limit", func(t *testing.T) {
		running := &fleet.SetupExperienceStatusPayload{RequireAllSoftware: true, Software: []*fleet.SetupExperienceStatusResult{
			{Status: fleet.SetupExperienceStatusRunning},
		}}
		runningNotRequired := &fleet.SetupExperienceStatusPayload{Software: []*fleet.SetupExperienceStatusResult{
			{Status: fleet.SetupExperienceStatusRunning},
		}}
		done := &fleet.SetupExperienceStatusPayload{Software: []*fleet.SetupExperienceStatusResult{
			{Status: fleet.SetupExperienceStatusSuccess},
		}}
		limit := fleet.WindowsZeroTouchSetupTimeLimit
		assert.Equal(t, setupRunning, SetupResult(running, limit-time.Second))
		assert.Equal(t, setupFailed, SetupResult(running, limit))
		assert.Equal(t, setupRunning, SetupResult(runningNotRequired, limit-time.Second))
		assert.Equal(t, setupFinished, SetupResult(runningNotRequired, limit), "without all software required, the end user gets in")
		assert.Equal(t, setupFinished, SetupResult(done, limit))
		assert.Equal(t, setupFinished, SetupResult(nil, limit))
	})

	t.Run("device profiles", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			require  bool
			statuses []fleet.MDMDeliveryStatus
			runFor   time.Duration
			want     setupResult
		}{
			{name: "pending", statuses: []fleet.MDMDeliveryStatus{fleet.MDMDeliveryVerified, fleet.MDMDeliveryPending}, want: setupRunning},
			{
				name: "pending at the time limit with all software required", require: true,
				statuses: []fleet.MDMDeliveryStatus{fleet.MDMDeliveryVerified, fleet.MDMDeliveryPending},
				runFor:   fleet.WindowsZeroTouchSetupTimeLimit, want: setupFailed,
			},
			{
				name: "pending at the time limit", statuses: []fleet.MDMDeliveryStatus{fleet.MDMDeliveryVerified, fleet.MDMDeliveryPending},
				runFor: fleet.WindowsZeroTouchSetupTimeLimit, want: setupFinished,
			},
			{
				name: "done at the time limit", statuses: []fleet.MDMDeliveryStatus{fleet.MDMDeliveryVerified, fleet.MDMDeliveryFailed},
				runFor: fleet.WindowsZeroTouchSetupTimeLimit, want: setupFinished,
			},
			{name: "failed", statuses: []fleet.MDMDeliveryStatus{fleet.MDMDeliveryFailed}, want: setupFinished},
			{
				name: "failed with all software required", require: true,
				statuses: []fleet.MDMDeliveryStatus{fleet.MDMDeliveryFailed}, want: setupFinished,
			},
			{name: "verifying", statuses: []fleet.MDMDeliveryStatus{fleet.MDMDeliveryVerifying, fleet.MDMDeliveryVerified}, want: setupRunning},
			{name: "verified", statuses: []fleet.MDMDeliveryStatus{fleet.MDMDeliveryVerified, fleet.MDMDeliveryVerified}, want: setupFinished},
			{name: "none", want: setupFinished},
		} {
			t.Run(tc.name, func(t *testing.T) {
				p := &fleet.SetupExperienceStatusPayload{
					RequireAllSoftware: tc.require,
					Software:           []*fleet.SetupExperienceStatusResult{{Status: fleet.SetupExperienceStatusSuccess}},
				}
				for _, st := range tc.statuses {
					p.ConfigurationProfiles = append(p.ConfigurationProfiles, &fleet.SetupExperienceConfigurationProfileResult{Status: st})
				}
				assert.Equal(t, tc.want, SetupResult(p, tc.runFor))
			})
		}
	})
}

func TestImageStateInSetup(t *testing.T) {
	for _, s := range []string{"IMAGE_STATE_GENERALIZE_RESEAL_TO_OOBE", "IMAGE_STATE_SPECIALIZE_RESEAL_TO_OOBE"} {
		assert.True(t, ImageStateInSetup(s), s)
	}
	for _, s := range []string{
		"IMAGE_STATE_COMPLETE", "IMAGE_STATE_UNDEPLOYABLE", "IMAGE_STATE_SPECIALIZE_RESEAL_TO_AUDIT", "", "something new",
	} {
		assert.False(t, ImageStateInSetup(s), s)
	}
}

func TestCanonicalOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"https://fleet.example.com":       "https://fleet.example.com",
		"https://Fleet.Example.com:443/":  "https://fleet.example.com",
		"https://fleet.example.com:8443":  "https://fleet.example.com:8443",
		"http://idp.example.com:80/sso":   "http://idp.example.com",
		"https://[::1]:443":               "https://[::1]",
		"not a url":                       "not a url",
		" https://fleet.example.com/path": "https://fleet.example.com",
	} {
		assert.Equal(t, want, canonicalOrigin(in), in)
	}
}

func TestAllowedViewProcess(t *testing.T) {
	roots := []string{`C:\Program Files (x86)\Microsoft\EdgeWebView\Application`, `C:\Program Files\Microsoft\EdgeWebView\Application\`}
	for image, want := range map[string]bool{
		`C:\Program Files (x86)\Microsoft\EdgeWebView\Application\131.0.2903.70\msedgewebview2.exe`: true,
		`c:\program files\microsoft\edgewebview\application\131.0.2903.70\MSEdgeWebView2.exe`:       true,
		`C:\Program Files (x86)\Microsoft\EdgeWebView\Application\..\..\..\Temp\msedgewebview2.exe`: false,
		`C:\Users\_fleetsignin\Downloads\msedgewebview2.exe`:                                        false,
		`C:\Program Files (x86)\Microsoft\EdgeWebView\Application\131.0.2903.70\cmd.exe`:            false,
		`C:\Program Files (x86)\Microsoft\EdgeWebView\ApplicationX\msedgewebview2.exe`:              false,
		`C:\Windows\System32\cmd.exe`: false,
		"":                            false,
	} {
		assert.Equal(t, want, allowedViewProcess(image, roots), image)
	}
	assert.False(t, allowedViewProcess(`C:\x\msedgewebview2.exe`, []string{""}), "an empty root allows nothing")
}

func TestForbiddenViewWindow(t *testing.T) {
	for _, tc := range []struct {
		class     string
		inViewJob bool
		want      bool
	}{
		{class: "Chrome_WidgetWin_1", inViewJob: true, want: false},
		{class: "FleetSignInView", inViewJob: true, want: false},
		{class: dialogWindowClass, inViewJob: true, want: true},
		{class: dialogWindowClass, inViewJob: false, want: true},
		{class: "ApplicationFrameWindow", inViewJob: false, want: true},
		{class: "Chrome_WidgetWin_1", inViewJob: false, want: true},
	} {
		assert.Equal(t, tc.want, forbiddenViewWindow(tc.class, tc.inViewJob), "%s in view job %t", tc.class, tc.inViewJob)
	}
}

func TestRunnerSetupStepsNotVisibleYet(t *testing.T) {
	h := newHarness(t)
	h.toSignIn()
	h.held()
	h.config(&fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
	})
	h.step()
	require.Equal(t, PhaseSetup, h.phase())

	// Fleet queued steps, but the status read doesn't see them yet: the gate stays.
	h.client.status = &fleet.SetupExperienceStatusPayload{}
	h.step()
	require.Equal(t, PhaseSetup, h.phase())

	// Also after a restart: the new run doesn't take the empty status as finished.
	h.runner = h.mustNewRunner()
	h.config(&fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
	})
	h.step()
	require.Equal(t, PhaseSetup, h.phase())
	require.Equal(t, 1, h.client.initCalls)

	// Steps that never show up (an admin removed them) don't keep the gate up for good.
	h.now = h.now.Add(setupItemsWait)
	h.step()
	require.Equal(t, PhaseReady, h.phase())
}

func TestRunnerSetupExperienceDisabled(t *testing.T) {
	h := newHarness(t)
	h.runner.disableSetupExperience = true
	h.toSignIn()
	h.held()
	h.config(&fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
	})
	h.step()
	h.step()
	require.Equal(t, PhaseReady, h.phase())
	require.Zero(t, h.client.initCalls)
	info, err := setupexperience.ReadSetupExperienceStatusFile(h.root)
	require.NoError(t, err)
	require.NotNil(t, info)
	require.NotNil(t, info.TimeFinished, "fleetd's regular setup experience doesn't start later either")

	// fleetd stopped after saving that setup started, before the password step: it doesn't wait for Fleet after the restart.
	st := h.runner.state
	st.Phase = PhaseSetup
	require.NoError(t, h.runner.writeState(st))
	h.runner = h.mustNewRunner()
	require.NotNil(t, h.runner)
	h.runner.disableSetupExperience = true
	h.client.statusErr = errors.New("fleet unreachable")
	h.step()
	require.Equal(t, PhaseReady, h.phase())
}

func TestRunnerSetupPageUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name      string
		breakPage func(h *harness)
	}{
		{name: "device token unreadable", breakPage: func(h *harness) { h.setupPageErr = errors.New("read device token: file in use") }},
		{name: "view config unwritable", breakPage: func(h *harness) {
			viewDir := filepath.Join(h.root, dirName, ViewDir)
			require.NoError(h.t, os.RemoveAll(viewDir))
			require.NoError(h.t, os.WriteFile(viewDir, nil, 0o600))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.toSignIn()
			h.held()
			h.config(&fleet.OrbitWindowsZeroTouch{
				Status:  fleet.WindowsZeroTouchSettingUp,
				EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
			})
			h.step()
			require.Equal(t, PhaseSetup, h.phase())

			// The progress page can't be shown: setup still finishes.
			tc.breakPage(h)
			h.client.status = &fleet.SetupExperienceStatusPayload{Software: []*fleet.SetupExperienceStatusResult{
				{Name: "7-Zip", Status: fleet.SetupExperienceStatusSuccess},
			}}
			h.step()
			require.Equal(t, PhaseReady, h.phase())
		})
	}
}

func TestRunnerWaitsForDeviceProfiles(t *testing.T) {
	h := newHarness(t)
	h.toSignIn()
	h.held()
	h.config(&fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
	})
	h.step()
	require.Equal(t, PhaseSetup, h.phase())

	// Software is done, but a device profile isn't delivered yet.
	h.client.status = &fleet.SetupExperienceStatusPayload{
		Software:              []*fleet.SetupExperienceStatusResult{{Name: "7-Zip", Status: fleet.SetupExperienceStatusSuccess}},
		ConfigurationProfiles: []*fleet.SetupExperienceConfigurationProfileResult{{Name: "Wi-Fi", Status: fleet.MDMDeliveryPending}},
	}
	h.step()
	require.Equal(t, PhaseSetup, h.phase())

	// It failed: setup goes on to the password step.
	h.client.status.ConfigurationProfiles[0].Status = fleet.MDMDeliveryFailed
	h.step()
	require.Equal(t, PhaseReady, h.phase())
}

func TestRunnerBreakOut(t *testing.T) {
	// Zero-touch still set the device up, so the files that bring a reset back to zero-touch stay.
	requireResetArmed := func(t *testing.T, h *harness) {
		t.Helper()
		setUp, known := SetUpWithZeroTouch(h.root)
		require.True(t, setUp)
		require.True(t, known)
		msi := filepath.Join(t.TempDir(), "2c33.msi")
		require.NoError(t, os.WriteFile(msi, []byte("msi"), 0o600))
		dir := filepath.Join(t.TempDir(), "AutoApply")
		require.NoError(t, armResetFor(h.root, dir, true, &fakeResetSystem{msi: msi}))
		require.FileExists(t, filepath.Join(dir, resetAnswerName))
		require.FileExists(t, filepath.Join(dir, resetMSIName))
	}
	settingUp := &fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
	}
	software := func(requireAll bool, status fleet.SetupExperienceStatusResultStatus) *fleet.SetupExperienceStatusPayload {
		return &fleet.SetupExperienceStatusPayload{
			RequireAllSoftware: requireAll,
			Software:           []*fleet.SetupExperienceStatusResult{{Name: "7-Zip", Status: status}},
		}
	}
	for _, tc := range []struct {
		name   string
		config *fleet.OrbitWindowsZeroTouch
		status *fleet.SetupExperienceStatusPayload
		phase  Phase
	}{
		{
			name:   "before the IdP sign-in",
			config: &fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: "https://fleet.example.com/mdm/sso"},
			phase:  PhaseSignIn,
		},
		{name: "during setup", config: settingUp, status: software(false, fleet.SetupExperienceStatusRunning), phase: PhaseSetup},
		{name: "after a failed install", config: settingUp, status: software(true, fleet.SetupExperienceStatusFailure), phase: PhaseSetupFailed},
		{name: "at the password step", config: settingUp, status: software(false, fleet.SetupExperienceStatusSuccess), phase: PhaseReady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.toSignIn()
			h.held()
			h.sys.enrollmentID = "ENROLLMENT-1"
			h.config(tc.config)
			h.client.status = tc.status
			h.step()
			h.step()
			require.Equal(t, tc.phase, h.phase())
			require.True(t, h.runner.AsksForHold())
			require.NotEmpty(t, h.sys.brokers)
			brokers := len(h.sys.brokers)

			// The broker tells fleetd and exits.
			h.breakOut()
			h.sys.brokers[brokers-1].exited = true
			require.False(t, h.step())
			require.Equal(t, PhaseDone, h.phase())
			require.False(t, h.runner.AsksForHold(), "a host IT deletes now isn't held as a new host")
			require.Equal(t, SignInState{Phase: PhaseDone, Status: statusBrokeOut}, h.signInState())
			require.True(t, h.viewConfig().Close)
			require.Len(t, h.sys.brokers, brokers, "the broker isn't started again")

			// The components go, and Fleet isn't told. MDM stays on, with the enrollment on SYSTEM.
			require.True(t, h.step())
			require.True(t, h.sys.removed)
			require.True(t, h.sys.viewAccountGone)
			require.Empty(t, h.client.results)
			require.Zero(t, h.restarts)
			require.NoFileExists(t, filepath.Join(h.root, dirName, BreakOutFile))
			require.Equal(t, []string{fleet.WindowsSystemAccountSID}, h.client.accountReports)

			// For good: a restart doesn't bring the gate back.
			active, err := Decide(h.root, true, h.sys)
			require.NoError(t, err)
			require.False(t, active)
			require.Nil(t, h.newRunner())

			requireResetArmed(t, h)
		})
	}

	// The setup account is retired and Fleet hasn't created the managed local admin yet: the gate stays, and the tile says why.
	awaiting := &fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: "https://fleet.example.com/mdm/sso"}
	for _, tc := range []struct {
		name   string
		config *fleet.OrbitWindowsZeroTouch
		status *fleet.SetupExperienceStatusPayload
		// startErr fails the start of the setup experience, and with it every step of setup.
		startErr error
		phase    Phase
	}{
		{name: "before the IdP sign-in", config: awaiting, phase: PhaseSignIn},
		{name: "after the IdP sign-in", config: &fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchSettingUp}, phase: PhaseSignIn},
		{name: "during setup", config: settingUp, status: software(false, fleet.SetupExperienceStatusRunning), phase: PhaseSetup},
		{name: "while setup can't start", config: settingUp, startErr: errors.New("no such host"), phase: PhaseSetup},
		{name: "after a failed install", config: settingUp, status: software(true, fleet.SetupExperienceStatusFailure), phase: PhaseSetupFailed},
		{name: "at the password step", config: settingUp, status: software(false, fleet.SetupExperienceStatusSuccess), phase: PhaseReady},
	} {
		t.Run("no account to sign in with "+tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.toSignIn()
			h.held()
			h.config(tc.config)
			h.client.status, h.client.initErr = tc.status, tc.startErr
			step := func() {
				h.now = h.now.Add(statusCheckInterval)
				if _, err := h.runner.step(h.now); err != nil {
					require.ErrorIs(t, err, tc.startErr)
				}
			}
			step()
			step()
			// Once more, so the tile shows this step's own status.
			step()
			require.Equal(t, tc.phase, h.phase())
			tile, brokers := h.signInState().Status, len(h.sys.brokers)

			// The broker tells fleetd and exits.
			h.sys.noSignInAccount = true
			h.breakOut()
			h.sys.brokers[brokers-1].exited = true
			step()
			require.NoFileExists(t, filepath.Join(h.root, dirName, BreakOutFile), "the next broker listens again")
			// The view would cover the notice, so the broker starts again after it. The password step's tile has no notice.
			notice, noticeBrokers := statusNoAccount, brokers
			if tc.phase == PhaseReady {
				notice, noticeBrokers = tile, brokers+1
			}
			step()
			require.Equal(t, tc.phase, h.phase())
			require.Equal(t, notice, h.signInState().Status)
			require.Len(t, h.sys.brokers, noticeBrokers)

			h.now = h.now.Add(noAccountNoticeTime)
			step()
			require.Equal(t, tile, h.signInState().Status, "the step's own status again")
			require.Len(t, h.sys.brokers, brokers+1, "at once: the broker didn't exit on its own")

			// Once Fleet created the managed local admin, the shortcut works, also during the notice of a press just before.
			h.breakOut()
			step()
			h.sys.noSignInAccount = false
			h.breakOut()
			step()
			require.Equal(t, SignInState{Phase: PhaseDone, Status: statusBrokeOut}, h.signInState())
		})
	}

	t.Run("account check fails", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.held()
		h.sys.noSignInAccount, h.sys.signInAccountErr = true, errors.New("rpc")
		h.breakOut()
		h.step()
		require.Equal(t, PhaseDone, h.phase(), "the way out stays when fleetd can't tell")
	})

	t.Run("offline", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.sys.enrollmentID = "ENROLLMENT-1"
		h.step()
		h.breakOut()
		h.step()
		require.Equal(t, PhaseDone, h.phase())

		// The gate is down without Fleet. Only a host Fleet holds moves its enrollment to SYSTEM, so that waits for Fleet.
		require.False(t, h.step())
		require.True(t, h.sys.removed)
		require.Zero(t, h.sys.bindCalls)
		h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn})
		require.True(t, h.step())
		require.Equal(t, []string{fleet.WindowsSystemAccountSID}, h.client.accountReports)
		require.Empty(t, h.client.results)
		requireResetArmed(t, h)
	})
}

func TestRunnerReportsEnrollmentAccount(t *testing.T) {
	awaiting := &fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: "https://fleet.example.com/mdm/sso"}

	t.Run("failed reports are sent again after a growing delay", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.config(awaiting)
		h.sys.enrollmentID = "ENROLLMENT-1"
		h.client.accountReportErr = errors.New("server error")
		h.step()
		require.Len(t, h.client.accountReports, 1)
		h.step()
		require.Len(t, h.client.accountReports, 1, "not before the delay")
		h.step()
		require.Len(t, h.client.accountReports, 2)
		require.Equal(t, 2*reportRetryMinDelay, h.runner.reportDelay)

		h.client.accountReportErr = nil
		h.now = h.now.Add(reportRetryMaxDelay)
		h.step()
		require.Len(t, h.client.accountReports, 3)
		h.step()
		require.Len(t, h.client.accountReports, 3, "once per enrollment")

		// The device enrolled again: the new enrollment is moved and reported too.
		h.sys.enrollmentID = "ENROLLMENT-2"
		h.step()
		require.Len(t, h.client.accountReports, 4)
	})

	t.Run("a new enrollment doesn't wait out the last one's delay", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.config(awaiting)
		h.sys.enrollmentID = "ENROLLMENT-1"
		h.client.accountReportErr = errors.New("server error")
		for range 8 {
			h.now = h.now.Add(reportRetryMaxDelay)
			h.step()
		}
		require.Equal(t, reportRetryMaxDelay, h.runner.reportDelay)
		reports := len(h.client.accountReports)

		h.client.accountReportErr = nil
		h.sys.enrollmentID = "ENROLLMENT-2"
		h.step()
		require.Len(t, h.client.accountReports, reports+1)
	})

	t.Run("a newer enrollment is reported before finishing", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.config(awaiting)
		h.sys.enrollmentID = "ENROLLMENT-1"
		h.step()
		h.breakOut()
		h.step()
		require.Equal(t, PhaseDone, h.phase())

		// Windows replaced the reported enrollment, and its report fails.
		h.sys.enrollmentID = "ENROLLMENT-2"
		h.client.accountReportErr = errors.New("offline")
		require.False(t, h.step())
		require.Len(t, h.client.accountReports, 2)
		h.client.accountReportErr = nil
		h.now = h.now.Add(reportRetryMaxDelay)
		require.True(t, h.step())
		require.Len(t, h.client.accountReports, 3)
	})

	// After a restart, the enrollment is checked before finishing: the one reported may not be the current one.
	for _, tc := range []struct {
		name        string
		enrollment  string
		wantReports int
	}{
		{name: "a newer enrollment found after a restart is reported", enrollment: "ENROLLMENT-2", wantReports: 3},
		{name: "a device whose enrollment is gone after a restart finishes", enrollment: "", wantReports: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.toSignIn()
			h.config(awaiting)
			h.sys.enrollmentID = "ENROLLMENT-1"
			h.step()
			h.breakOut()
			h.step()
			h.sys.enrollmentID = "ENROLLMENT-2"
			h.client.accountReportErr = errors.New("offline")
			require.False(t, h.step())

			h.runner = h.mustNewRunner()
			h.client.accountReportErr = nil
			h.sys.bindErr = errors.New("registry unreadable")
			require.False(t, h.step())
			h.sys.bindErr = nil
			h.sys.enrollmentID = tc.enrollment
			require.True(t, h.step())
			require.Len(t, h.client.accountReports, tc.wantReports)
		})
	}

	t.Run("Fleet held the host before a restart while offline", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.config(awaiting)
		h.step()
		h.runner = h.mustNewRunner()
		h.sys.enrollmentID = "ENROLLMENT-1"
		h.client.accountReportErr = errors.New("offline")
		h.step()
		require.Equal(t, []string{fleet.WindowsSystemAccountSID}, h.client.accountReports, "moved, and reported once Fleet is reachable")
	})
}

func TestRunnerSetupAccount(t *testing.T) {
	t.Run("password changed once per run during windows setup", func(t *testing.T) {
		h := newHarness(t)
		// The components aren't there yet, so the step fails, and the password changes anyway.
		_, err := h.runner.step(h.now)
		require.Error(t, err)
		require.Equal(t, 1, h.sys.setupAccountPasswordChanges())
		_, _ = h.runner.step(h.now)
		require.Equal(t, 1, h.sys.setupAccountPasswordChanges())

		// Windows can apply unattend.xml again after a restart.
		h.runner = h.mustNewRunner()
		_, _ = h.runner.step(h.now)
		require.Equal(t, 2, h.sys.setupAccountPasswordChanges())
		require.True(t, h.sys.setupAccount, "not deleted during windows setup")
	})

	t.Run("account created after fleetd started", func(t *testing.T) {
		h := newHarness(t)
		h.sys.setupAccount = false
		_, _ = h.runner.step(h.now)
		require.Zero(t, h.sys.setupAccountPasswordChanges())
		h.sys.setupAccount = true
		_, _ = h.runner.step(h.now)
		require.Equal(t, 1, h.sys.setupAccountPasswordChanges())
	})

	t.Run("failed password change is retried", func(t *testing.T) {
		h := newHarness(t)
		h.sys.setupAccountPasswordErr = errors.New("access denied")
		_, _ = h.runner.step(h.now)
		require.Zero(t, h.sys.setupAccountPasswordChanges())
		h.sys.setupAccountPasswordErr = nil
		_, _ = h.runner.step(h.now)
		require.Equal(t, 1, h.sys.setupAccountPasswordChanges())
	})

	t.Run("ending early during windows setup still deletes it later", func(t *testing.T) {
		h := newHarness(t)
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.enrollmentID = "ENROLLMENT-1"
		h.held()
		// Someone signed in during Windows setup with an account of their own, and IT canceled zero-touch in Fleet.
		h.sys.consoleUser = `DESKTOP-1\jane.doe2`
		h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchCanceled})
		h.step()
		require.Equal(t, PhaseDone, h.phase())
		require.False(t, h.step())
		require.True(t, h.sys.removed)
		require.True(t, h.sys.setupAccount, "the account stays until windows setup ends")
		require.False(t, h.sys.shiftF10Allowed, "Shift+F10 stays off during windows setup")

		// Windows setup ended, but the delete fails: the runner isn't finished, also across a restart.
		h.sys.inSetup = false
		h.sys.setupAccountDeleteErr = errors.New("profile in use")
		require.False(t, h.step())
		h.runner = h.mustNewRunner()
		require.NotNil(t, h.runner)
		require.False(t, h.step())
		require.True(t, h.sys.setupAccount)

		h.sys.setupAccountDeleteErr = nil
		require.True(t, h.step())
		require.True(t, h.sys.shiftF10Allowed)
		require.Equal(t, []string{"password", "deleted"}, h.sys.setupAccountEvents)
		require.Nil(t, h.newRunner())
	})

	// What Windows answers fleetd's MDM enrollment as SYSTEM at the sign-in screen.
	noUser := fmt.Errorf("RegisterDeviceWithManagement failed: %w", windowsmdm.ErrNoSignedInUser)
	enrollArgs := windowsmdm.EnrollmentArgs{DiscoveryURL: "https://fleet.example.com/api/mdm/microsoft/discovery"}

	t.Run("enrolls in mdm at the sign-in screen, and is deleted once the enrollment moved to system", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.held()
		require.True(t, h.sys.setupAccount, "kept after windows setup while the device isn't enrolled")
		// While it's kept, each run of fleetd changes its password, as during windows setup.
		h.runner = h.mustNewRunner()
		h.step()
		require.Equal(t, 2, h.sys.setupAccountPasswordChanges())

		h.sys.mdmEnrollErr = noUser
		require.ErrorIs(t, h.runner.EnrollInMDM(enrollArgs), windowsmdm.ErrNoSignedInUser)
		attemptRecord := filepath.Join(h.root, dirName, mdmEnrollAttemptFile)
		require.Equal(t, attemptRecord, h.sys.mdmEnrollArgs.AttemptRecordPath)
		// The setup account's attempt doesn't start while SYSTEM's runs. Windows refuses that one too, and fleetd asks again.
		h.runner.mdmEnrollMu.Lock()
		h.step()
		h.runner.mdmEnrollMu.Unlock()
		require.Empty(t, h.sys.mdmEnrollments)
		require.Error(t, h.runner.EnrollInMDM(enrollArgs))
		h.step()
		require.Len(t, h.sys.mdmEnrollments, 1)
		require.Equal(t, attemptRecord, h.sys.mdmEnrollArgs.AttemptRecordPath, "the setup account's attempt is noted too")
		resolves := h.sys.mdmResolves

		// The device is enrolled, but the attempt hasn't ended: nothing moves yet, and asking again starts no second one. Not from
		// SYSTEM either, which would first remove the enrollment that's being made, as one that Windows never finished.
		h.sys.enrollmentID, h.sys.enrollmentAsSetupAccount = "ENROLLMENT-1", true
		require.Error(t, h.runner.EnrollInMDM(enrollArgs))
		h.step()
		require.Len(t, h.sys.mdmEnrollments, 1)
		require.Equal(t, 2, h.sys.mdmEnrollCalls)
		require.False(t, h.sys.mdmEnrollments[0].exited, "still running")
		require.Equal(t, []string{"password", "password"}, h.sys.setupAccountEvents)
		require.Equal(t, resolves, h.sys.mdmResolves, "an attempt that runs isn't one that was cut off")

		// An earlier failure's retry delay doesn't hold up resolving when this attempt ends.
		h.runner.mdmResolveNextAttempt = h.now.Add(time.Minute)
		h.sys.mdmEnrollments[0].exited = true
		h.step()
		require.Greater(t, h.sys.mdmResolves, resolves)
		require.Equal(t, []string{fleet.WindowsSystemAccountSID}, h.client.accountReports)
		require.Error(t, h.runner.EnrollInMDM(enrollArgs))
		require.Equal(t, 3, h.sys.mdmEnrollCalls, "once the attempt ended, SYSTEM's is made again")
		h.step()
		require.Equal(t, []string{"password", "password", "enrollment moved", "deleted"}, h.sys.setupAccountEvents)
	})

	t.Run("enrolls in mdm while the sign-in page waits for the WebView2 runtime", func(t *testing.T) {
		h := newHarness(t)
		h.sys.noWebView = true
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.held()
		h.step()
		require.Zero(t, h.sys.bindCalls, "not during Windows setup, before the sign-in screen is up")
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.step()
		h.sys.mdmEnrollErr = noUser
		require.ErrorIs(t, h.runner.EnrollInMDM(enrollArgs), windowsmdm.ErrNoSignedInUser)
		h.step()
		require.Len(t, h.sys.mdmEnrollments, 1)
		h.sys.enrollmentID, h.sys.enrollmentAsSetupAccount = "ENROLLMENT-1", true
		h.sys.mdmEnrollments[0].exited = true
		h.client.accountReportErr = errors.New("offline")
		h.step()
		require.Equal(t, []string{"password", "enrollment moved"}, h.sys.setupAccountEvents, "moved to system during the wait")

		// A restart before Fleet got the report: it's sent during the wait, not only at the sign-in page.
		h.runner = h.mustNewRunner()
		h.client.accountReportErr = nil
		h.held()
		require.Equal(t, []string{fleet.WindowsSystemAccountSID, fleet.WindowsSystemAccountSID}, h.client.accountReports)
		require.Equal(t, PhasePreparing, h.phase())
		binds := h.sys.bindCalls
		h.step()
		require.Equal(t, binds, h.sys.bindCalls, "an enrollment that isn't the setup account's stays as it is during the wait")
	})

	for _, tc := range []struct {
		name      string
		enrollErr error
		prepare   func(h *harness)
	}{
		{name: "another error", enrollErr: errors.New("RegisterDeviceWithManagement failed"), prepare: func(h *harness) {
			h.toSignIn()
			h.held()
		}},
		{name: "fleet doesn't hold the host", enrollErr: noUser, prepare: func(h *harness) { h.toSignIn() }},
		{name: "fleet no longer holds the host", enrollErr: noUser, prepare: func(h *harness) {
			h.toSignIn()
			h.held()
			h.config(nil)
			h.step()
		}},
		{name: "during windows setup", enrollErr: noUser, prepare: func(h *harness) {
			h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn})
			_, _ = h.runner.step(h.now)
		}},
		{name: "the account is gone", enrollErr: noUser, prepare: func(h *harness) {
			h.toSignIn()
			h.sys.enrollmentID = "ENROLLMENT-1"
			h.held()
			require.False(h.t, h.sys.setupAccount)
			// The device was unenrolled since.
			h.sys.enrollmentID = ""
		}},
	} {
		t.Run("mdm enrollment isn't made as the setup account: "+tc.name, func(t *testing.T) {
			h := newHarness(t)
			tc.prepare(h)
			h.sys.mdmEnrollErr = tc.enrollErr
			require.Equal(t, tc.enrollErr, h.runner.EnrollInMDM(enrollArgs))
			_, _ = h.runner.step(h.now)
			require.Empty(t, h.sys.mdmEnrollments)
		})
	}

	t.Run("failed mdm enrollment is tried again after a growing delay", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.held()
		h.sys.mdmEnrollErr = noUser
		// The receiver asks at every config, and the step that follows starts the enrollment if it's time.
		ask := func() {
			require.Error(t, h.runner.EnrollInMDM(enrollArgs))
			_, err := h.runner.step(h.now)
			require.NoError(t, err)
		}
		h.sys.mdmEnrollStartErr = errors.New("logon failure")
		ask()
		h.sys.mdmEnrollStartErr = nil
		ask()
		require.Empty(t, h.sys.mdmEnrollments, "not before the delay")
		h.now = h.now.Add(mdmEnrollRetryMinDelay)
		ask()
		require.Len(t, h.sys.mdmEnrollments, 1)

		// It returns without an enrollment.
		h.sys.mdmEnrollments[0].exited = true
		ask()
		require.Equal(t, 2*mdmEnrollRetryMinDelay, h.runner.mdmEnrollDelay)
		h.now = h.now.Add(2 * mdmEnrollRetryMinDelay)
		ask()
		require.Len(t, h.sys.mdmEnrollments, 2)

		// It doesn't return, and zero-touch ends meanwhile: the account stays for it until it's stopped.
		h.breakOut()
		ask()
		ask()
		require.True(t, h.sys.setupAccount)
		h.now = h.now.Add(mdmEnrollTimeLimit + time.Second)
		ask()
		require.True(t, h.sys.mdmEnrollments[1].exited, "stopped")
		// That counts as a failure too, and the delay stops growing.
		h.runner.mdmEnrollDelay = mdmEnrollRetryMaxDelay
		ask()
		require.Equal(t, mdmEnrollRetryMaxDelay, h.runner.mdmEnrollDelay)
	})

	t.Run("mdm enrollment attempt that was cut off keeps the account until it's resolved", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		// fleetd starts after a power cut during the attempt. Windows may still finish the enrollment it was making.
		h.sys.mdmAttemptPending, h.sys.mdmResolves = true, 0
		h.runner = h.mustNewRunner()
		require.Equal(t, 1, h.sys.mdmResolves, "before fleetd can enroll again")
		h.sys.enrollmentID = "ENROLLMENT-1"
		h.held()
		require.True(t, h.sys.setupAccount, "it may have to enroll again")

		// Resolving the attempt fails: it's tried again after a growing delay.
		h.sys.mdmResolveErr = errors.New("access denied")
		h.step()
		resolves := h.sys.mdmResolves
		h.step()
		require.Equal(t, resolves, h.sys.mdmResolves, "not before the delay")
		h.now = h.now.Add(mdmEnrollRetryMinDelay)
		h.step()
		require.Equal(t, 2*mdmEnrollRetryMinDelay, h.runner.mdmResolveDelay)

		h.sys.mdmAttemptPending, h.sys.mdmResolveErr = false, nil
		h.now = h.now.Add(2 * mdmEnrollRetryMinDelay)
		// Not during SYSTEM's attempt either.
		h.runner.mdmEnrollMu.Lock()
		h.step()
		h.runner.mdmEnrollMu.Unlock()
		require.Equal(t, resolves+1, h.sys.mdmResolves)
		require.Zero(t, h.sys.bindCalls, "what the attempt left isn't moved to SYSTEM")
		h.step()
		require.False(t, h.sys.setupAccount)
		require.Equal(t, []string{fleet.WindowsSystemAccountSID}, h.client.accountReports)
	})

	t.Run("enrollment that still belongs to it keeps the account until it moved to system", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		// Fleet doesn't hold the host yet, so fleetd doesn't move the enrollment.
		h.sys.enrollmentID, h.sys.enrollmentAsSetupAccount = "ENROLLMENT-1", true
		h.step()
		require.Equal(t, []string{"password"}, h.sys.setupAccountEvents)
		h.held()
		require.Equal(t, []string{fleet.WindowsSystemAccountSID}, h.client.accountReports)
		h.step()
		require.Equal(t, []string{"password", "enrollment moved", "deleted"}, h.sys.setupAccountEvents)
	})

	for _, tc := range []struct {
		name    string
		prepare func(h *harness)
		moves   bool
	}{
		{name: "moved first on a host fleet holds", prepare: func(h *harness) { h.held() }, moves: true},
		{name: "not moved on a host fleet never held", prepare: func(*harness) {}},
		{name: "not moved on a host fleet no longer sets up", prepare: func(h *harness) {
			h.held()
			h.config(nil)
		}},
	} {
		t.Run("enrollment that still belongs to it after zero-touch ended is "+tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.toSignIn()
			tc.prepare(h)
			h.breakOut()
			h.sys.enrollmentID, h.sys.enrollmentAsSetupAccount = "ENROLLMENT-1", true
			h.sys.bindErr = errors.New("access denied")
			h.step()
			h.step()
			require.Equal(t, PhaseDone, h.phase())
			require.Equal(t, tc.moves, h.sys.setupAccount, "kept only while fleetd still moves the enrollment")
			h.sys.bindErr = nil
			h.step()
			h.step()
			events := []string{"password", "deleted"}
			if tc.moves {
				events = []string{"password", "enrollment moved", "deleted"}
			}
			require.Equal(t, events, h.sys.setupAccountEvents)
		})
	}
}

// Windows can lose the last seconds before a power loss, and with them an account's deletion, while fleetd's saved state is kept.
func TestRunnerDeletedAccountsBack(t *testing.T) {
	restart := func(t *testing.T, st State, sys *fakeSystem) *harness {
		h := &harness{t: t, root: t.TempDir(), sys: sys, client: &fakeClient{}, now: time.Now()}
		require.NoError(t, writeJSON(filepath.Join(h.root, dirName, stateFile), st))
		h.runner = h.newRunner()
		return h
	}
	saved := func(h *harness) State {
		st, err := readState(filepath.Join(h.root, dirName))
		require.NoError(h.t, err)
		return st
	}
	finished := State{
		Phase: PhaseDone, FleetHeld: true, CompletedReported: true, BoundEnrollmentID: "ENROLLMENT-1",
		SetupAccountDeleted: true, Finished: true,
	}

	completed := &fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchCompleted}

	t.Run("finished", func(t *testing.T) {
		ended := State{Phase: PhaseDone, FleetHeld: true, SetupAccountDeleted: true, Finished: true}
		keptUser := State{Phase: PhaseInactive, KeptUser: true, AfterReset: true, SetupAccountDeleted: true, Finished: true}
		unreported := finished
		unreported.BoundEnrollmentID, unreported.MovedEnrollmentID = "", "ENROLLMENT-1"
		keptUnreported := keptUser
		keptUnreported.MovedEnrollmentID = "ENROLLMENT-1"
		for _, tc := range []struct {
			name   string
			state  State
			sys    *fakeSystem
			config *fleet.OrbitWindowsZeroTouch
			events []string
		}{
			{"setup account", finished, &fakeSystem{setupAccount: true}, nil, []string{"deleted"}},
			{"view account", finished, &fakeSystem{viewAccount: true}, nil, nil},
			{"with Fleet's config", finished, &fakeSystem{setupAccount: true}, completed, []string{"deleted"}},
			{"mdm enrollment back too", finished, &fakeSystem{setupAccount: true, enrollmentAsSetupAccount: true}, completed,
				[]string{"enrollment moved", "deleted"}},
			{"mdm enrollment that zero-touch never moved", ended,
				&fakeSystem{setupAccount: true, enrollmentAsSetupAccount: true}, completed, []string{"deleted"}},
			{"reset that kept accounts", keptUser, &fakeSystem{setupAccount: true}, nil, []string{"deleted"}},
			{"mdm enrollment back after a move Fleet never got", unreported,
				&fakeSystem{setupAccount: true, enrollmentAsSetupAccount: true}, nil,
				[]string{"enrollment moved", "deleted"}},
			{"mdm enrollment back after a kept-accounts move Fleet never got", keptUnreported,
				&fakeSystem{setupAccount: true, enrollmentAsSetupAccount: true}, nil,
				[]string{"enrollment moved", "deleted"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tc.sys.enrollmentID = "ENROLLMENT-1"
				h := restart(t, tc.state, tc.sys)
				require.NotNil(t, h.runner)
				require.False(t, h.runner.AsksForHold())
				require.False(t, h.runner.ComponentsNeeded())
				require.True(t, h.runner.SignInScreenReleased())
				if tc.config != nil {
					h.config(tc.config)
				}
				require.True(t, h.step())
				require.Equal(t, tc.events, h.sys.setupAccountEvents)
				require.False(t, h.sys.viewAccount)
				require.Empty(t, h.client.results)
				require.Empty(t, h.client.accountReports)
				require.Equal(t, tc.state, saved(h))
				require.Nil(t, h.newRunner())
			})
		}
	})

	t.Run("finished, with another mdm enrollment", func(t *testing.T) {
		for _, asSetupAccount := range []bool{false, true} {
			h := restart(t, finished, &fakeSystem{
				setupAccount: true, enrollmentID: "ENROLLMENT-2", enrollmentAsSetupAccount: asSetupAccount,
			})
			require.True(t, h.step())
			require.False(t, h.sys.setupAccount)
			require.False(t, h.sys.enrollmentAsSetupAccount, "deleting the account it belongs to can unenroll the device")
			require.Equal(t, asSetupAccount, h.sys.bindCalls == 1, "one that isn't the setup account's stays as it is")
			require.Empty(t, h.client.accountReports)
		}
	})

	t.Run("finished, and the mdm enrollment can't be moved at first", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			sys       *fakeSystem
			bindCalls int
		}{
			{"error", &fakeSystem{bindErr: errors.New("access denied")}, 1},
			{"nothing moved", &fakeSystem{bindMovesNothing: true}, 1},
			{"its account can't be checked", &fakeSystem{enrollmentErr: errors.New("access denied")}, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tc.sys.setupAccount, tc.sys.viewAccount = true, true
				tc.sys.enrollmentID, tc.sys.enrollmentAsSetupAccount = "ENROLLMENT-1", true
				h := restart(t, finished, tc.sys)
				require.False(t, h.step())
				require.Equal(t, tc.bindCalls, h.sys.bindCalls)
				require.Equal(t, []string{"password"}, h.sys.setupAccountEvents, "it stays while the enrollment can belong to it")
				require.False(t, h.sys.viewAccount, "this one doesn't wait for the enrollment")
				require.Equal(t, finished, saved(h))

				h.sys.bindErr, h.sys.bindMovesNothing, h.sys.enrollmentErr = nil, false, nil
				require.True(t, h.step())
				require.Equal(t, []string{"password", "enrollment moved", "deleted"}, h.sys.setupAccountEvents)
			})
		}
	})

	t.Run("finished, and only the view account is back", func(t *testing.T) {
		h := restart(t, finished, &fakeSystem{viewAccount: true, enrollmentID: "ENROLLMENT-1", enrollmentAsSetupAccount: true})
		require.True(t, h.step())
		require.False(t, h.sys.viewAccount)
		require.Zero(t, h.sys.bindCalls, "an account that isn't zero-touch's can have the setup account's name")
	})

	t.Run("finished, and the view account can't be deleted at first", func(t *testing.T) {
		h := restart(t, finished, &fakeSystem{setupAccount: true, viewAccount: true, deleteViewErr: errors.New("profile in use")})
		_, err := h.runner.step(h.now)
		require.Error(t, err)
		require.Equal(t, []string{"deleted"}, h.sys.setupAccountEvents)
		require.Equal(t, finished, saved(h), "another restart now goes on from here, not from the end of setup")
		h.sys.deleteViewErr = nil
		require.True(t, h.step())
		require.False(t, h.sys.viewAccount)
	})

	t.Run("finished, and the accounts can't be checked at first", func(t *testing.T) {
		h := restart(t, finished, &fakeSystem{setupAccount: true, accountExistsErr: errors.New("not ready")})
		require.NotNil(t, h.runner)
		require.False(t, h.step())
		require.True(t, h.sys.setupAccount)
		h.sys.accountExistsErr = nil
		require.True(t, h.step())
		require.Equal(t, []string{"deleted"}, h.sys.setupAccountEvents)
	})

	t.Run("done, and the setup account can't be checked at first", func(t *testing.T) {
		st := finished
		st.Finished = false
		sys := &fakeSystem{setupAccount: true, enrollmentID: "ENROLLMENT-1", accountExistsErr: errors.New("not ready")}
		h := restart(t, st, sys)
		require.False(t, h.step())
		require.False(t, saved(h).Finished)
		h.sys.accountExistsErr = nil
		require.True(t, h.step())
		require.Equal(t, []string{"deleted"}, h.sys.setupAccountEvents)
		want := finished
		want.MovedEnrollmentID = "ENROLLMENT-1"
		require.Equal(t, want, saved(h))
	})

	t.Run("done, waiting for the mdm enrollment", func(t *testing.T) {
		st := State{Phase: PhaseDone, FleetHeld: true, CompletedReported: true, SetupAccountDeleted: true}
		h := restart(t, st, &fakeSystem{setupAccount: true})
		require.False(t, h.step())
		require.Equal(t, []string{"deleted"}, h.sys.setupAccountEvents)
		require.Equal(t, st, saved(h))
	})

	t.Run("at the sign-in page, with its mdm enrollment back too", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.held()
		h.sys.enrollmentID, h.sys.enrollmentAsSetupAccount = "ENROLLMENT-1", true
		h.step()
		h.step()
		require.Equal(t, []string{"password", "enrollment moved", "deleted"}, h.sys.setupAccountEvents)

		h.sys.setupAccount, h.sys.enrollmentAsSetupAccount, h.sys.setupAccountEvents = true, true, nil
		h.runner = h.mustNewRunner()
		h.held()
		h.step()
		require.Equal(t, []string{"password", "enrollment moved", "deleted"}, h.sys.setupAccountEvents,
			"deleting the account that an enrollment belongs to can unenroll the device")
		require.Len(t, h.client.accountReports, 1)
	})

	t.Run("windows setup runs again", func(t *testing.T) {
		h := restart(t, finished, &fakeSystem{setupAccount: true, inSetup: true, enrollmentID: "ENROLLMENT-1"})
		require.False(t, h.step())
		require.Equal(t, []string{"password"}, h.sys.setupAccountEvents, "never deleted during windows setup")
	})

	t.Run("zero-touch never ran", func(t *testing.T) {
		require.Nil(t, restart(t, State{Phase: PhaseInactive}, &fakeSystem{setupAccount: true, viewAccount: true}).runner)
		h := &harness{t: t, root: t.TempDir(), sys: &fakeSystem{setupAccount: true, viewAccount: true}, client: &fakeClient{}}
		require.Nil(t, h.newRunner())
	})
}

func TestRunnerRestartResumes(t *testing.T) {
	settingUp := &fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example", FullName: "Jane Doe"},
	}
	software := func(requireAll bool, status fleet.SetupExperienceStatusResultStatus) *fleet.SetupExperienceStatusPayload {
		return &fleet.SetupExperienceStatusPayload{
			RequireAllSoftware: requireAll,
			Software:           []*fleet.SetupExperienceStatusResult{{Name: "7-Zip", Status: status}},
		}
	}
	for _, tc := range []struct {
		name   string
		config *fleet.OrbitWindowsZeroTouch
		status *fleet.SetupExperienceStatusPayload
		phase  Phase
	}{
		{name: "sign-in", config: &fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn}, phase: PhaseSignIn},
		{name: "setup", config: settingUp, status: software(false, fleet.SetupExperienceStatusRunning), phase: PhaseSetup},
		{name: "failed install", config: settingUp, status: software(true, fleet.SetupExperienceStatusFailure), phase: PhaseSetupFailed},
		{name: "password step", config: settingUp, status: software(false, fleet.SetupExperienceStatusSuccess), phase: PhaseReady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.toSignIn()
			h.held()
			h.config(tc.config)
			h.client.status = tc.status
			h.step()
			h.step()
			h.step()
			require.Equal(t, tc.phase, h.phase())
			brokers := len(h.sys.brokers)
			signIn := h.signInState()

			// fleetd restarted: its broker is gone, and Fleet's config comes again.
			for _, b := range h.sys.brokers {
				b.exited = true
			}
			h.runner = h.mustNewRunner()
			require.NotNil(t, h.runner)
			h.config(tc.config)
			h.step()
			require.Equal(t, tc.phase, h.phase())
			require.Equal(t, signIn, h.signInState())
			require.Len(t, h.sys.brokers, brokers+1, "a broker is back on the sign-in screen")
			require.True(t, h.runner.ComponentsNeeded())
			require.LessOrEqual(t, h.client.initCalls, 1, "the setup experience isn't started again")
			require.Zero(t, h.restarts)
		})
	}

	t.Run("end user signs in while fleetd restarts", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.held()
		for _, b := range h.sys.brokers {
			b.exited = true
		}
		h.runner = h.mustNewRunner()
		require.NotNil(t, h.runner)
		// The saved hold is what tells this install's setting_up from an earlier install's.
		h.config(settingUp)
		h.client.status = &fleet.SetupExperienceStatusPayload{}
		h.step()
		h.step()
		require.NotEqual(t, PhaseSignIn, h.phase())
		require.True(t, h.runner.FleetWorkMayRun())
	})

	t.Run("windows setup", func(t *testing.T) {
		h := newHarness(t)
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.step()
		require.Equal(t, PhasePreparing, h.phase())
		active, err := Decide(h.root, true, h.sys)
		require.NoError(t, err)
		require.True(t, active, "still held after a restart")
		h.runner = h.mustNewRunner()
		h.step()
		require.Equal(t, PhasePreparing, h.phase())
		require.Equal(t, 2, h.sys.setupAccountPasswordChanges())
	})
}

func TestBrokerPhases(t *testing.T) {
	for _, tc := range []struct {
		phase     Phase
		close     bool
		breakOut  bool
		runs      bool
		showsView bool
	}{
		{phase: "", runs: false, showsView: false},
		{phase: PhaseInactive, runs: false, showsView: false},
		{phase: PhasePreparing, runs: true, showsView: false},
		{phase: PhaseSignIn, runs: true, showsView: true},
		{phase: PhaseSignIn, close: true, runs: true, showsView: false},
		{phase: PhaseSetup, runs: true, showsView: true},
		{phase: PhaseSetupFailed, runs: true, showsView: true},
		{phase: PhaseReady, runs: true, showsView: false},
		{phase: PhaseDone, runs: false, showsView: false},
		{phase: PhaseSignIn, breakOut: true, runs: false, showsView: false},
		{phase: PhasePreparing, breakOut: true, runs: false, showsView: false},
		{phase: PhaseReady, breakOut: true, runs: false, showsView: false},
	} {
		t.Run(fmt.Sprintf("%s close=%v break-out=%v", tc.phase, tc.close, tc.breakOut), func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, ViewDir), 0o700))
			require.NoError(t, writeJSON(filepath.Join(dir, SignInStateFile), SignInState{Phase: tc.phase}))
			require.NoError(t, writeJSON(filepath.Join(dir, ViewDir, ViewConfigFile), ViewConfig{Close: tc.close}))
			if tc.breakOut {
				require.NoError(t, os.WriteFile(filepath.Join(dir, BreakOutFile), nil, 0o600))
			}
			assert.Equal(t, tc.runs, brokerRuns(dir))
			assert.Equal(t, tc.showsView, brokerShowsView(dir))
		})
	}
}

func TestRunnerBreakOutWhilePreparing(t *testing.T) {
	t.Run("view account can't be prepared", func(t *testing.T) {
		h := newHarness(t)
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.sys.prepareViewErr = errors.New("account exists")
		_, err := h.runner.step(h.now)
		require.Error(t, err)
		require.False(t, h.sys.installed, "the gate doesn't go up")
		require.Empty(t, h.sys.brokers)
	})

	t.Run("install fails halfway", func(t *testing.T) {
		h := newHarness(t)
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.sys.installErr = errors.New("registry")
		_, err := h.runner.step(h.now)
		require.Error(t, err)
		require.Len(t, h.sys.brokers, 1, "Ctrl+Shift+X works in case part of the gate is up")
		require.False(t, h.runner.SignInScreenReleased())

		h.breakOut()
		h.sys.brokers[0].exited = true
		h.step()
		require.Equal(t, PhaseDone, h.phase())
		require.Equal(t, SignInState{Phase: PhaseDone, Status: statusBrokeOut}, h.signInState())
		require.True(t, h.runner.SignInScreenReleased(), "osquery no longer waits for orbit to enroll")
	})

	t.Run("not while the prewarm runs", func(t *testing.T) {
		h := newHarness(t)
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.sys.prewarmRunning = true
		h.step()
		require.Equal(t, 1, h.sys.prewarms)
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.step()
		require.Empty(t, h.sys.brokers)
		require.Equal(t, PhasePreparing, h.phase())

		h.sys.prewarm.exited = true
		h.step()
		require.Len(t, h.sys.brokers, 1)
		require.Equal(t, PhaseSignIn, h.phase())
		h.step()
		require.Len(t, h.sys.brokers, 1, "the same broker shows the sign-in page")
	})
}

func TestRunnerBreakOutAfterEndUserSignedIn(t *testing.T) {
	h := newHarness(t)
	h.toSignIn()
	h.held()
	h.config(&fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
	})
	h.client.status = &fleet.SetupExperienceStatusPayload{
		Software: []*fleet.SetupExperienceStatusResult{{Name: "7-Zip", Status: fleet.SetupExperienceStatusSuccess}},
	}
	h.step()
	h.step()
	h.step()
	require.Equal(t, PhaseReady, h.phase())

	// Ctrl+Shift+X as the end user's sign-in goes through: setup finished, and Fleet is told.
	h.sys.consoleUser = `ZTDEVICE\jane`
	h.breakOut()
	h.step()
	require.Equal(t, PhaseDone, h.phase())
	h.sys.inSetup = false
	h.step()
	require.Equal(t, []fleet.WindowsZeroTouchStatus{fleet.WindowsZeroTouchCompleted}, h.client.results)
	require.Equal(t, SignInState{Phase: PhaseDone}, h.signInState())
}

func TestRunnerEndEarlyRestartsFleetd(t *testing.T) {
	for _, tc := range []struct {
		name          string
		setupStarted  bool
		breakOut      bool
		wantRestarts  int
		wantSignIn    SignInState
		wantCompleted int
	}{
		{name: "deleted before the setup experience", wantRestarts: 1, wantSignIn: SignInState{Phase: PhaseDone, Status: statusEndedEarly}},
		{name: "deleted during the setup experience", setupStarted: true, wantSignIn: SignInState{Phase: PhaseDone, Status: statusEndedEarly}},
		{name: "break-out before the setup experience", breakOut: true, wantSignIn: SignInState{Phase: PhaseDone, Status: statusBrokeOut}},
		{name: "break-out during the setup experience", setupStarted: true, breakOut: true,
			wantSignIn: SignInState{Phase: PhaseDone, Status: statusBrokeOut}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.toSignIn()
			h.held()
			h.sys.enrollmentID = "ENROLLMENT-1"
			h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn})
			switch {
			case tc.setupStarted:
				h.config(&fleet.OrbitWindowsZeroTouch{
					Status:  fleet.WindowsZeroTouchSettingUp,
					EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
				})
				h.client.status = &fleet.SetupExperienceStatusPayload{
					Software: []*fleet.SetupExperienceStatusResult{{Name: "7-Zip", Status: fleet.SetupExperienceStatusRunning}},
				}
				h.step()
				h.step()
				require.Equal(t, PhaseSetup, h.phase())
			case !tc.breakOut:
				// Not held before the IdP sign-in waits (TestRunnerCanceled), so this is right after it.
				h.config(&fleet.OrbitWindowsZeroTouch{
					Status:  fleet.WindowsZeroTouchSettingUp,
					EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
				})
				h.step()
				require.Equal(t, PhaseSetup, h.phase())
			default:
				h.step()
			}
			if tc.breakOut {
				h.breakOut()
			} else {
				// IT deleted the host, and Fleet doesn't hold it again.
				require.NoError(t, h.runner.Run(&fleet.OrbitConfig{}))
			}
			h.step()
			require.Equal(t, PhaseDone, h.phase())
			require.True(t, h.runner.SignInScreenReleased())

			// A restart before the cleanup keeps the reason, and Fleet still isn't told setup completed.
			h.runner = h.mustNewRunner()
			require.NotNil(t, h.runner)
			require.True(t, h.runner.SignInScreenReleased(), "before its first step")
			h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn})
			require.True(t, h.step())
			require.Equal(t, tc.wantSignIn, h.signInState())
			require.Equal(t, tc.wantRestarts, h.restarts)
			require.Empty(t, h.client.results)
			require.True(t, h.sys.removed)
		})
	}
}

func TestRunnerSetupInProgressUnknown(t *testing.T) {
	h := newHarness(t)
	h.sys.enrollmentID = "ENROLLMENT-1"
	h.sys.setupInProgressE = errors.New("registry")
	_, _ = h.runner.step(h.now)
	h.sys.inSetup = false
	_, _ = h.runner.step(h.now)
	require.Empty(t, h.sys.setupAccountEvents, "neither changed nor deleted while it's unknown whether windows setup runs")

	h.sys.setupInProgressE = nil
	_, _ = h.runner.step(h.now)
	require.Equal(t, []string{"deleted"}, h.sys.setupAccountEvents)
}

func TestRunnerStateCantBeAccessed(t *testing.T) {
	t.Run("unreadable", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		stateDir := filepath.Join(h.root, dirName, stateFile)
		require.NoError(t, os.Remove(stateDir))
		require.NoError(t, os.Mkdir(stateDir, 0o700)) // reading it fails, as with access denied

		active, err := Decide(h.root, true, h.sys)
		require.NoError(t, err)
		require.False(t, active)
		h.runner = h.mustNewRunner()
		require.NotNil(t, h.runner, "the runner starts, to take the gate down")
	})

	t.Run("hold can't be saved", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		// A directory where the state file goes makes only that file's writes fail.
		statePath := filepath.Join(h.root, dirName, stateFile)
		require.NoError(t, os.Remove(statePath))
		require.NoError(t, os.MkdirAll(filepath.Join(statePath, "blocked"), 0o700))
		const url = "https://fleet.example.com/mdm/sso"
		h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: url})
		h.step()
		require.Empty(t, h.viewConfig().URL, "the sign-in page waits for the hold to be saved")
		require.True(t, h.runner.FleetWorkMayRun(), "the gate follows Fleet's hold, saved or not")

		require.NoError(t, os.RemoveAll(statePath))
		h.step()
		require.Equal(t, url, h.viewConfig().URL)
		st, err := readState(filepath.Join(h.root, dirName))
		require.NoError(t, err)
		require.True(t, st.FleetHeld)
	})

	t.Run("gate can't be recorded as down", func(t *testing.T) {
		if os.Geteuid() == 0 || runtime.GOOS == "windows" {
			t.Skip("root, and anyone on Windows, can write a read-only directory")
		}
		h := newHarness(t)
		h.toSignIn()
		h.config(&fleet.OrbitWindowsZeroTouch{
			Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: "https://fleet.example.com/mdm/sso",
		})
		h.step()
		dir := filepath.Join(h.root, dirName)
		require.NoError(t, os.Chmod(dir, 0o500))       //nolint:gosec // a directory needs its execute bit
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // a directory needs its execute bit
		h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchCompleted})
		_, err := h.runner.step(h.now)
		require.Error(t, err)
		require.True(t, h.sys.removed, "the credential provider goes anyway")

		require.NoError(t, os.Chmod(dir, 0o700)) //nolint:gosec // a directory needs its execute bit
		h.step()
		require.Equal(t, PhaseDone, h.phase())
	})
}

func TestRunnerSignInStatuses(t *testing.T) {
	t.Run("setting up before Fleet tells who signed in", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.held()
		h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchSettingUp})
		h.step()
		require.Equal(t, PhaseSignIn, h.phase())

		// Ctrl+Shift+X keeps working while it waits.
		h.sys.brokers[0].exited = true
		h.step()
		h.runner.brokerNextStart = time.Time{}
		h.step()
		require.Len(t, h.sys.brokers, 2)
		require.Equal(t, PhaseSignIn, h.phase())

		h.config(&fleet.OrbitWindowsZeroTouch{
			Status:  fleet.WindowsZeroTouchSettingUp,
			EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
		})
		h.step()
		require.Equal(t, PhaseSetup, h.phase())
	})

	// Only fleetd reports these, from later phases: once Fleet held this install, the saved state is behind Fleet's.
	for _, status := range []fleet.WindowsZeroTouchStatus{fleet.WindowsZeroTouchCompleted, fleet.WindowsZeroTouchFailed} {
		t.Run(string(status), func(t *testing.T) {
			h := newHarness(t)
			h.toSignIn()
			h.config(&fleet.OrbitWindowsZeroTouch{
				Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: "https://fleet.example.com/mdm/sso",
			})
			h.step()
			h.config(&fleet.OrbitWindowsZeroTouch{Status: status})
			h.step()
			require.Equal(t, PhaseDone, h.phase())
			require.Equal(t, statusEndedEarly, h.signInState().Status)
			h.step()
			require.True(t, h.sys.removed)
			require.Empty(t, h.client.results)
		})
	}
}

func TestRunnerSetupTimeAcrossRestarts(t *testing.T) {
	settingUp := &fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
	}
	h := newHarness(t)
	h.toSignIn()
	h.held()
	h.config(settingUp)
	h.client.status = &fleet.SetupExperienceStatusPayload{
		RequireAllSoftware: true,
		Software:           []*fleet.SetupExperienceStatusResult{{Name: "7-Zip", Status: fleet.SetupExperienceStatusRunning}},
	}
	require.False(t, h.sys.awake, "the computer may sleep at the sign-in page")
	h.step()
	h.step()
	require.Equal(t, 1, h.client.initCalls)
	for range 2 {
		h.now = h.now.Add(time.Hour)
		h.step()
	}
	require.Equal(t, PhaseSetup, h.phase())

	// fleetd restarts, and the wall clock jumped meanwhile (a new device's first time sync): that isn't setup time.
	h.runner = h.mustNewRunner()
	h.config(settingUp)
	h.now = h.now.Add(10 * time.Hour)
	h.step()
	require.Equal(t, PhaseSetup, h.phase())
	// Asked once per run, with a limit: a setup that can't end doesn't keep the computer awake for good.
	require.Equal(t, []time.Duration{keepAwakeLimit, keepAwakeLimit}, h.sys.awakeLimits)

	// The time limit counts the time before the restart too.
	h.now = h.now.Add(time.Hour)
	h.step()
	require.Equal(t, PhaseSetupFailed, h.phase())
	require.False(t, h.sys.awake)
}

func TestRunnerFleetUnreachableAfterSetup(t *testing.T) {
	h := newHarness(t)
	h.toSignIn()
	h.held()
	h.sys.enrollmentID = "ENROLLMENT-1"
	h.config(&fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
	})
	h.step()
	h.client.status = &fleet.SetupExperienceStatusPayload{Software: []*fleet.SetupExperienceStatusResult{
		{Name: "7-Zip", Status: fleet.SetupExperienceStatusSuccess},
	}}
	h.step()
	require.Equal(t, PhaseReady, h.phase())

	// Fleet can't be reached from the password step on: the end user still signs in.
	h.client.resultErr = errors.New("fleet unreachable")
	h.step()
	h.sys.consoleUser = `DESKTOP-1\jane`
	h.step()
	require.Equal(t, PhaseDone, h.phase())
	h.now = h.now.Add(statusCheckInterval)
	_, err := h.runner.step(h.now)
	require.Error(t, err)
	require.True(t, h.sys.removed)
	// The device is cleaned up without Fleet.
	require.Equal(t, 1, h.componentsRemoved)
	require.NoDirExists(t, filepath.Join(h.root, dirName, ViewDir))
	require.True(t, h.sys.shiftF10Allowed)

	// The completion is reported once Fleet is back, also after a restart.
	h.runner = h.mustNewRunner()
	require.NotNil(t, h.runner)
	_, err = h.runner.step(h.now)
	require.Error(t, err)
	h.client.resultErr = nil
	require.True(t, h.step())
	require.Equal(t, []fleet.WindowsZeroTouchStatus{
		fleet.WindowsZeroTouchCompleted, fleet.WindowsZeroTouchCompleted, fleet.WindowsZeroTouchCompleted,
	}, h.client.results)
	require.Nil(t, h.newRunner())
}

func TestRunnerHeldAgainAfterSignIn(t *testing.T) {
	const newURL = "https://fleet.example.com/mdm/sso?new_hold=1"
	for _, tc := range []struct {
		name  string
		phase Phase
	}{
		{"setting up", PhaseSetup},
		{"setup failed", PhaseSetupFailed},
		{"password step", PhaseReady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.toSignIn()
			h.held()
			h.config(&fleet.OrbitWindowsZeroTouch{
				Status:  fleet.WindowsZeroTouchSettingUp,
				EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example", FullName: "Jane Doe"},
			})
			h.step()
			h.client.status = &fleet.SetupExperienceStatusPayload{Software: []*fleet.SetupExperienceStatusResult{
				{Name: "7-Zip", Status: fleet.SetupExperienceStatusRunning},
			}}
			h.step()
			switch tc.phase {
			case PhaseSetupFailed:
				h.client.status.RequireAllSoftware = true
				h.client.status.Software[0].Status = fleet.SetupExperienceStatusFailure
				h.step()
				h.step()
				require.Equal(t, []fleet.WindowsZeroTouchStatus{fleet.WindowsZeroTouchFailed}, h.client.results)
			case PhaseReady:
				h.client.status.Software[0].Status = fleet.SetupExperienceStatusSuccess
				h.step()
				h.step()
				require.True(t, h.viewConfig().Close)
			}
			require.Equal(t, tc.phase, h.phase())
			require.True(t, h.runner.AsksForHold())

			// IT deleted the host, and Fleet holds this install again as a new host: the end user signs in again.
			h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: newURL})
			h.step()
			require.Equal(t, PhaseSignIn, h.phase())
			require.Equal(t, newURL, h.viewConfig().URL)
			require.False(t, h.viewConfig().Close)
			require.Equal(t, SignInState{Phase: PhaseSignIn, Status: statusSignIn}, h.signInState())
			st, err := readState(filepath.Join(h.root, dirName))
			require.NoError(t, err)
			require.Equal(t, PhaseSignIn, st.Phase)
			require.Empty(t, st.Username)
			require.False(t, st.SetupStarted)
			require.False(t, st.FailedReported)

			// The new sign-in starts setup again for the new host, and its result goes to it.
			h.config(&fleet.OrbitWindowsZeroTouch{
				Status:  fleet.WindowsZeroTouchSettingUp,
				EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "bob@acme.example", FullName: "Bob Smith"},
			})
			h.step()
			h.client.status = &fleet.SetupExperienceStatusPayload{Software: []*fleet.SetupExperienceStatusResult{
				{Name: "7-Zip", Status: fleet.SetupExperienceStatusSuccess},
			}}
			h.step()
			h.step()
			require.Equal(t, 2, h.client.initCalls)
			require.Equal(t, SignInState{Phase: PhaseReady, FullName: "Bob Smith", Username: "bob"}, h.signInState())
			h.sys.consoleUser = `DESKTOP-1\bob`
			h.step()
			require.Equal(t, PhaseDone, h.phase())
			require.False(t, h.runner.AsksForHold())
			h.step()
			require.Equal(t, fleet.WindowsZeroTouchCompleted, h.client.results[len(h.client.results)-1])
		})
	}

	// The end user is signing in to Windows: the credential provider records the account after creating it.
	for _, tc := range []struct {
		name     string
		created  func(h *harness)
		recorded bool
	}{
		{"password step after the account was recorded", func(h *harness) {
			require.NoError(t, os.WriteFile(filepath.Join(h.root, dirName, AccountFile), []byte(`{"username":"jane"}`), 0o600))
		}, true},
		{"password step while the account is being created", func(h *harness) { h.sys.accounts["jane"] = true }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.toSignIn()
			h.held()
			h.config(&fleet.OrbitWindowsZeroTouch{
				Status:  fleet.WindowsZeroTouchSettingUp,
				EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
			})
			h.step()
			h.client.status = &fleet.SetupExperienceStatusPayload{Software: []*fleet.SetupExperienceStatusResult{
				{Name: "7-Zip", Status: fleet.SetupExperienceStatusSuccess},
			}}
			h.step()
			require.Equal(t, PhaseReady, h.phase())
			require.True(t, h.runner.AsksForHold())
			tc.created(h)
			if tc.recorded {
				require.False(t, h.runner.AsksForHold(), "an enrollment between two steps sees the account")
			}
			h.step()
			require.False(t, h.runner.AsksForHold())

			h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: newURL})
			h.step()
			require.Equal(t, PhaseReady, h.phase())
			st := h.signInState()
			require.Equal(t, PhaseReady, st.Phase, "the password step is back")
			require.Equal(t, "jane", st.Username)
			h.sys.consoleUser = `DESKTOP-1\jane`
			h.step()
			require.Equal(t, PhaseDone, h.phase())
		})
	}

	t.Run("account created after the password step closed", func(t *testing.T) {
		h := newHarness(t)
		h.toSignIn()
		h.held()
		h.config(&fleet.OrbitWindowsZeroTouch{
			Status:  fleet.WindowsZeroTouchSettingUp,
			EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
		})
		h.step()
		h.client.status = &fleet.SetupExperienceStatusPayload{Software: []*fleet.SetupExperienceStatusResult{
			{Name: "7-Zip", Status: fleet.SetupExperienceStatusSuccess},
		}}
		h.step()
		h.step()
		require.Equal(t, PhaseReady, h.signInState().Phase)

		// The account shows up between fleetd's check and the closed password step: fleetd stays at the password step.
		h.sys.nameTakenHook = func(name string) {
			if h.signInState().Phase != PhaseReady {
				h.sys.accounts[name] = true
			}
		}
		h.config(&fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: newURL})
		h.step()
		require.Equal(t, PhaseReady, h.phase())
		require.Equal(t, PhaseReady, h.signInState().Phase)
	})
}

// Ctrl+Shift+X keeps working while fleetd can't write the files the sign-in screen reads, without showing a sign-in link from
// an older view configuration.
func TestRunnerSignInFilesUnwritable(t *testing.T) {
	// blockWrites makes every write of the file fail, with an older one left in place.
	blockWrites := func(t *testing.T, path, older string) {
		require.NoError(t, os.WriteFile(path, []byte(older), 0o600))
		require.NoError(t, os.MkdirAll(path+".tmp", 0o700))
	}
	for _, tc := range []struct {
		name       string
		setup      bool
		block      func(t *testing.T, dir string)
		wantBroker bool
	}{
		{
			name: "older view configuration removed",
			block: func(t *testing.T, dir string) {
				path := filepath.Join(dir, ViewDir, ViewConfigFile)
				blockWrites(t, path, `{"url":"https://fleet.example.com/mdm/sso?earlier"}`)
			},
			wantBroker: true,
		},
		{
			name: "older view configuration stays",
			block: func(t *testing.T, dir string) {
				path := filepath.Join(dir, ViewDir, ViewConfigFile)
				require.NoError(t, os.Remove(path))
				require.NoError(t, os.MkdirAll(filepath.Join(path, "busy"), 0o700))
			},
		},
		{
			name: "sign-in state",
			block: func(t *testing.T, dir string) {
				blockWrites(t, filepath.Join(dir, SignInStateFile), `{"phase":"preparing"}`)
			},
			wantBroker: true,
		},
		{
			name:  "sign-in state during setup",
			setup: true,
			block: func(t *testing.T, dir string) {
				blockWrites(t, filepath.Join(dir, SignInStateFile), `{"phase":"sign_in"}`)
			},
			wantBroker: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.toSignIn()
			h.held()
			cfg := &fleet.OrbitWindowsZeroTouch{Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInURL: "https://fleet.example.com/mdm/sso"}
			if tc.setup {
				cfg = &fleet.OrbitWindowsZeroTouch{
					Status:  fleet.WindowsZeroTouchSettingUp,
					EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
				}
				h.client.status = &fleet.SetupExperienceStatusPayload{Software: []*fleet.SetupExperienceStatusResult{
					{Name: "7-Zip", Status: fleet.SetupExperienceStatusRunning},
				}}
				h.config(cfg)
				h.step()
				h.step()
				require.Equal(t, PhaseSetup, h.phase())
			}
			brokers := len(h.sys.brokers)

			// fleetd restarted: its broker is gone.
			for _, b := range h.sys.brokers {
				b.exited = true
			}
			tc.block(t, filepath.Join(h.root, dirName))
			h.runner = h.mustNewRunner()
			h.config(cfg)
			_, err := h.runner.step(h.now.Add(statusCheckInterval))
			require.Error(t, err)
			if !tc.wantBroker {
				require.Len(t, h.sys.brokers, brokers)
				return
			}
			require.Len(t, h.sys.brokers, brokers+1, "the broker listens for Ctrl+Shift+X")
			if b, err := os.ReadFile(filepath.Join(h.root, dirName, ViewDir, ViewConfigFile)); err == nil {
				require.NotContains(t, string(b), "earlier")
			}
		})
	}
}

func TestRunnerReadyViewCloseFails(t *testing.T) {
	h := newHarness(t)
	h.toSignIn()
	h.held()
	h.config(&fleet.OrbitWindowsZeroTouch{
		Status:  fleet.WindowsZeroTouchSettingUp,
		EndUser: &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "jane@acme.example"},
	})
	h.step()
	h.client.status = &fleet.SetupExperienceStatusPayload{Software: []*fleet.SetupExperienceStatusResult{
		{Name: "7-Zip", Status: fleet.SetupExperienceStatusSuccess},
	}}
	// A directory where the view config's temporary file goes makes every write of it fail.
	tmp := filepath.Join(h.root, dirName, ViewDir, ViewConfigFile) + ".tmp"
	require.NoError(t, os.MkdirAll(tmp, 0o700))
	h.step()
	require.Equal(t, PhaseReady, h.phase())
	h.step()
	require.Equal(t, PhaseReady, h.signInState().Phase, "the broker closes the view on the ready phase")

	h.sys.consoleUser = `DESKTOP-1\jane`
	h.step()
	require.Equal(t, PhaseDone, h.phase(), "the end user's sign-in is still noticed")
}

// fakeUpdateCheck is fleetd's update check, with the answer the test sets.
type fakeUpdateCheck struct {
	mu      sync.Mutex
	calls   int
	updated bool
	err     error
	// block, if set, holds a check until the test closes it.
	block chan struct{}
}

func (c *fakeUpdateCheck) check() (bool, error) {
	c.mu.Lock()
	c.calls++
	updated, err, block := c.updated, c.err, c.block
	c.mu.Unlock()
	if block != nil {
		<-block
	}
	return updated, err
}

// answer sets what the checks that start from now on return, without blocking.
func (c *fakeUpdateCheck) answer(updated bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.updated, c.err, c.block = updated, err, nil
}

func (c *fakeUpdateCheck) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// stepAfterUpdateCheck runs a step once the update check under way, if any, has its answer.
func (h *harness) stepAfterUpdateCheck() {
	require.Eventually(h.t, func() bool { return h.runner.updateCheck == nil || len(h.runner.updateCheck) == 1 },
		5*time.Second, time.Millisecond)
	h.step()
}

// retryUpdateCheck runs a whole update check that starts from now on: fleetd starts one updateCheckInterval after a failed one.
func (h *harness) retryUpdateCheck() {
	h.stepAfterUpdateCheck()
	h.now = h.now.Add(updateCheckInterval)
	h.step()
	h.stepAfterUpdateCheck()
}

func TestRunnerUpdateBeforeSignIn(t *testing.T) {
	const signInURL = "https://fleet.example.com/mdm/sso"
	offline := errors.New("update metadata: no such host")
	// start returns a device at the sign-in screen, with fleetd's first update check under way.
	start := func(t *testing.T, updateCheck *fakeUpdateCheck) *harness {
		h := newHarness(t)
		h.checkForUpdates = updateCheck.check
		h.runner = h.mustNewRunner()
		h.toSignIn()
		require.Eventually(t, func() bool { return updateCheck.count() > 0 }, 5*time.Second, time.Millisecond,
			"checked from fleetd's start, during Windows setup")
		return h
	}
	requireUpdatingPage := func(t *testing.T, h *harness) {
		view := h.viewConfig()
		require.True(t, view.Updating)
		require.Empty(t, view.URL)
		require.Equal(t, statusUpdating, h.signInState().Status)
		require.False(t, h.runner.HoldsUpdates(), "an update may still restart fleetd")
	}
	requireSignInPage := func(t *testing.T, h *harness) {
		view := h.viewConfig()
		require.False(t, view.Updating)
		require.Equal(t, signInURL, view.URL)
		require.Equal(t, statusSignIn, h.signInState().Status)
		require.True(t, h.runner.HoldsUpdates())
	}

	t.Run("up to date", func(t *testing.T) {
		updateCheck := &fakeUpdateCheck{}
		h := start(t, updateCheck)
		h.stepAfterUpdateCheck()
		h.held()
		requireSignInPage(t, h)
		require.Equal(t, 1, updateCheck.count())
	})

	t.Run("offline, then up to date", func(t *testing.T) {
		updateCheck := &fakeUpdateCheck{err: offline}
		h := start(t, updateCheck)
		h.stepAfterUpdateCheck()
		require.False(t, h.viewConfig().Updating, "Fleet hasn't answered: the waiting page stays")

		h.held()
		requireUpdatingPage(t, h)
		calls := updateCheck.count()
		h.retryUpdateCheck()
		require.Greater(t, updateCheck.count(), calls, "tried again")
		requireUpdatingPage(t, h)

		updateCheck.answer(false, nil)
		h.retryUpdateCheck()
		requireSignInPage(t, h)
		require.Zero(t, h.restarts)
	})

	for _, tc := range []struct {
		name string
		err  error
		// enrolls has the setup account's MDM enrollment running when the update lands. stuck: it never ends, and can't be stopped.
		enrolls, stuck bool
	}{
		{name: "an update restarts fleetd before the sign-in page"},
		{name: "an update that also failed in part restarts fleetd", err: errors.New("update desktop: timeout")},
		{name: "an update waits for the setup account's MDM enrollment", enrolls: true},
		{name: "an update doesn't wait for an MDM enrollment past its time limit", enrolls: true, stuck: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The update lands once the device is at the sign-in screen.
			updateCheck := &fakeUpdateCheck{updated: true, err: tc.err, block: make(chan struct{})}
			h := start(t, updateCheck)
			h.held()
			requireUpdatingPage(t, h)
			if tc.enrolls {
				h.sys.mdmEnrollErr = windowsmdm.ErrNoSignedInUser
				require.Error(t, h.runner.EnrollInMDM(windowsmdm.EnrollmentArgs{}))
				h.step()
				require.Len(t, h.sys.mdmEnrollments, 1)
			}
			close(updateCheck.block)
			h.stepAfterUpdateCheck()
			if tc.enrolls {
				// fleetd's restart would cut the enrollment off, so both kinds of update wait for it.
				require.Zero(t, h.restarts)
				require.True(t, h.runner.HoldsUpdates())
				require.True(t, h.viewConfig().Updating)
				if tc.stuck {
					h.sys.mdmEnrollments[0].stuck = true
					h.now = h.now.Add(mdmEnrollTimeLimit + time.Second)
				} else {
					h.sys.mdmEnrollments[0].exited = true
				}
				h.step()
			}
			require.Equal(t, 1, h.restarts)
			require.Zero(t, h.restartsAfterHold, "a periodic check mustn't exit fleetd before the phase is saved")
			require.Equal(t, 1, updateCheck.count())
			require.False(t, h.runner.HoldsUpdates())

			// The updated fleetd prepares again, whichever update check restarted it: it registers the updated credential
			// provider. Then it finds nothing newer, and shows the sign-in page.
			updateCheck.answer(false, nil)
			installs := h.sys.installs
			h.runner = h.mustNewRunner()
			h.held()
			h.stepAfterUpdateCheck()
			h.step()
			require.Equal(t, installs+1, h.sys.installs)
			requireSignInPage(t, h)
			require.Equal(t, 1, h.restarts)
		})
	}

	t.Run("a download fleetd gave up on ends the wait", func(t *testing.T) {
		updateCheck := &fakeUpdateCheck{err: fmt.Errorf("update orbit: skipped getting target: %w", &retry.ExcessRetriesError{})}
		h := start(t, updateCheck)
		h.held()
		h.stepAfterUpdateCheck()
		h.step()
		requireSignInPage(t, h)
		require.Equal(t, 1, updateCheck.count(), "no retry for a target fleetd skips for a day")
		require.Zero(t, h.restarts)
	})

	t.Run("the time limit", func(t *testing.T) {
		// The update is still downloading when the limit passes.
		updateCheck := &fakeUpdateCheck{updated: true, block: make(chan struct{})}
		h := start(t, updateCheck)
		h.held()
		requireUpdatingPage(t, h)
		h.now = h.now.Add(updateGateLimit - 2*statusCheckInterval)
		h.step()
		requireUpdatingPage(t, h)
		h.step()
		requireSignInPage(t, h)

		close(updateCheck.block)
		h.stepAfterUpdateCheck()
		require.Zero(t, h.restarts, "an update that lands during the sign-in doesn't restart fleetd")
		require.Equal(t, 1, h.restartsAfterHold, "fleetd restarts for it once setup is done")
		requireSignInPage(t, h)
		h.now = h.now.Add(time.Minute)
		h.step()
		require.Equal(t, 1, updateCheck.count(), "no check during the sign-in")
	})

	t.Run("the time limit counts from Fleet's first answer during Windows setup", func(t *testing.T) {
		updateCheck := &fakeUpdateCheck{err: offline}
		h := newHarness(t)
		h.checkForUpdates = updateCheck.check
		h.runner = h.mustNewRunner()
		require.NoError(t, os.MkdirAll(h.components, 0o700))
		h.held()
		require.Equal(t, PhasePreparing, h.phase())

		h.now = h.now.Add(updateGateLimit)
		h.sys.inSetup, h.sys.signInScreenUp = false, true
		h.step()
		require.Equal(t, PhaseSignIn, h.phase())
		h.step()
		requireSignInPage(t, h)
	})

	t.Run("a restart at the sign-in page keeps the page", func(t *testing.T) {
		updateCheck := &fakeUpdateCheck{err: offline}
		h := newHarness(t)
		h.toSignIn()
		h.held()
		require.Equal(t, signInURL, h.viewConfig().URL)

		h.checkForUpdates = updateCheck.check
		installs := h.sys.installs
		// Twice while Fleet can't be reached: the view's config loses the URL, and the view keeps its page.
		for range 2 {
			h.runner = h.mustNewRunner()
			h.step()
			require.Empty(t, h.viewConfig().URL)
			require.True(t, h.runner.HoldsUpdates(), "the view keeps its page until Fleet answers")
		}
		h.held()
		h.step()
		requireSignInPage(t, h)
		require.Zero(t, updateCheck.count())
		require.Equal(t, installs, h.sys.installs, "the sign-in screen isn't prepared again under the end user")
	})

	t.Run("a host Fleet doesn't hold keeps taking updates", func(t *testing.T) {
		updateCheck := &fakeUpdateCheck{err: offline}
		h := start(t, updateCheck)
		h.config(nil)
		h.step()
		h.step()
		require.True(t, h.viewConfig().Waiting)
		require.False(t, h.runner.HoldsUpdates())
	})
}

func TestRunnerHoldsUpdates(t *testing.T) {
	h := newHarness(t)
	require.False(t, h.runner.HoldsUpdates())
	h.toSignIn()
	h.step()
	require.False(t, h.runner.HoldsUpdates(), "waiting for Fleet")
	h.held()
	require.True(t, h.runner.HoldsUpdates(), "at the sign-in page")

	h.now = h.now.Add(updateHoldLimit / 2)
	h.step()
	require.True(t, h.runner.HoldsUpdates())
	// The hold lapses for a moment: the limit doesn't start again.
	h.runner.signInPageShown = false
	require.False(t, h.runner.wantsUpdatesHeld(h.now))
	h.step()
	require.True(t, h.runner.HoldsUpdates())
	h.now = h.now.Add(updateHoldLimit / 2)
	h.step()
	require.False(t, h.runner.HoldsUpdates(), "a device left at the sign-in page takes updates again")

	h.runner = h.mustNewRunner()
	h.held()
	require.True(t, h.runner.HoldsUpdates(), "each run of fleetd holds them again")
	h.runner.updateHoldDeadline.Store(time.Now().UnixNano())
	require.False(t, h.runner.HoldsUpdates(), "the limit ends the hold even if the steps stopped running")
	for phase, held := range map[Phase]bool{
		PhasePreparing: false, PhaseSetup: true, PhaseSetupFailed: false, PhaseReady: true, PhaseDone: false,
	} {
		h.runner.state.Phase = phase
		require.Equal(t, held, h.runner.wantsUpdatesHeld(h.now), phase)
	}
}
