// Package zerotouch runs Windows zero-touch setup on the device: from Windows setup (OOBE) to the end user's first
// sign-in, with Fleet's sign-in page and setup experience on the Windows sign-in screen.
//
// fleetd built with zero-touch enrolls during Windows setup, and Fleet holds the host. At the sign-in screen a credential
// provider shows only Fleet's tile with its password fields hidden, and a web view, run by a hidden low-privilege account
// on the sign-in desktop, shows Fleet's end user authentication page. Once the end user signs in with the IdP there,
// Fleet releases the host: fleetd starts the setup experience and shows its progress in the view. When it's done, the
// credential provider asks the end user to choose a password, creates their local account and signs them in. fleetd then
// removes the sign-in screen components and moves the Windows MDM enrollment to the SYSTEM account, so deleting a user
// profile can't unenroll the device.
package zerotouch

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	setupexperience "github.com/fleetdm/fleet/v4/orbit/pkg/setup_experience"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/rs/zerolog/log"
)

// Phase is where the device is in zero-touch setup. It's persisted, so setup resumes after a restart.
type Phase string

const (
	// PhaseInactive: not a zero-touch device (fleetd wasn't built for it, or was installed after Windows setup).
	PhaseInactive Phase = "inactive"
	// PhasePreparing: Windows setup is running. fleetd installs the sign-in screen components.
	PhasePreparing Phase = "preparing"
	// PhaseSignIn: the sign-in screen shows Fleet's sign-in page until the end user signs in with the IdP.
	PhaseSignIn Phase = "sign_in"
	// PhaseSetup: Fleet released the host; the setup experience runs and the sign-in screen shows its progress.
	PhaseSetup Phase = "setup"
	// PhaseSetupFailed: a required setup step failed. The password fields stay hidden until an admin cancels.
	PhaseSetupFailed Phase = "setup_failed"
	// PhaseReady: the credential provider asks the end user to choose a password and creates their account.
	PhaseReady Phase = "ready"
	// PhaseDone: setup finished (or an admin canceled it) and the sign-in screen components are gone.
	PhaseDone Phase = "done"
)

const (
	// dirName is the zero-touch directory under fleetd's root directory. Only SYSTEM and Administrators can write it.
	dirName = "zero-touch"
	// stateFile is fleetd's own state.
	stateFile = "state.json"
	// SignInStateFile is what the credential provider reads, next to its DLL: whether to show the password fields, and
	// for whom.
	SignInStateFile = "sign-in.json"
	// AccountFile is written by the credential provider once it created the end user's account.
	AccountFile = "account.json"
	// ViewDir holds the view's configuration. Only SYSTEM, Administrators and the view's logon session can read it.
	ViewDir = "view"
	// ViewConfigFile is the view's configuration in ViewDir.
	ViewConfigFile = "view.json"

	// ViewExecutable and CredentialProviderDLL are the files in the TUF target's directory (update.WindowsSignInTarget).
	ViewExecutable        = "fleet-sign-in-view.exe"
	CredentialProviderDLL = "fleet_credential_provider.dll" //nolint:gosec // G101 false positive: a file name, not a credential

	loopInterval        = 2 * time.Second
	statusCheckInterval = 5 * time.Second
	// setupItemsWait is how long after starting the setup experience an empty status still means its steps aren't visible
	// yet (a read replica behind the write that queued them), not that there's nothing to do.
	setupItemsWait = time.Minute

	// A broker that exits soon after it started (the view keeps crashing) is started again after a growing delay.
	brokerQuickExit     = time.Minute
	brokerRetryMinDelay = 5 * time.Second
	brokerRetryMaxDelay = 5 * time.Minute

	// phaseUnreadable stands for a state file that can't be parsed (cut short by a power loss): like an unknown phase,
	// setup can't resume, and the sign-in screen gate is taken down.
	phaseUnreadable Phase = "unreadable"
)

// State is fleetd's persisted zero-touch state.
type State struct {
	Phase Phase `json:"phase"`
	// Username and FullName are the end user's local account, from the IdP account Fleet linked at the sign-in.
	Username string `json:"username,omitempty"`
	FullName string `json:"full_name,omitempty"`
	// SetupStarted is set once fleetd started the setup experience after the release.
	SetupStarted bool `json:"setup_started,omitempty"`
	// Canceled is set when an admin canceled setup in Fleet.
	Canceled bool `json:"canceled,omitempty"`
	// CompletedReported is set once Fleet knows setup finished.
	CompletedReported bool `json:"completed_reported,omitempty"`
	// BoundEnrollmentID is the Windows MDM enrollment fleetd moved to SYSTEM and reported to Fleet.
	BoundEnrollmentID string `json:"bound_enrollment_id,omitempty"`
}

// SignInState is what the credential provider reads.
type SignInState struct {
	Phase    Phase  `json:"phase"`
	Status   string `json:"status,omitempty"`
	FullName string `json:"name,omitempty"`
	Username string `json:"username,omitempty"`
}

// ViewConfig is what the sign-in screen's web view reads.
type ViewConfig struct {
	// URL is the page to show: Fleet's sign-in page, then the setup page.
	URL string `json:"url,omitempty"`
	// AllowedOrigins are the origins the view may navigate to.
	AllowedOrigins []string `json:"allowed_origins,omitempty"`
	// Close asks the view to close (setup is done).
	Close bool `json:"close,omitempty"`
}

// Client is what zero-touch needs from Fleet.
type Client interface {
	InitiateSetupExperience() (fleet.SetupExperienceInitResult, error)
	GetSetupExperienceStatus(resetFailedSetupSteps bool) (*fleet.SetupExperienceStatusPayload, error)
	ReportWindowsMDMBoundToSystem() error
	ReportWindowsZeroTouchCompleted() error
}

// System is what zero-touch needs from Windows.
type System interface {
	// SetupInProgress reports whether Windows setup (OOBE) is still running.
	SetupInProgress() (bool, error)
	// WebViewRuntimeInstalled reports whether the WebView2 runtime the view needs is installed.
	WebViewRuntimeInstalled() bool
	// SignInScreenUp reports whether Windows setup finished and the sign-in screen is up with nobody signed in.
	SignInScreenUp() bool
	// ConsoleUser is the user signed in at the console, or "".
	ConsoleUser() string
	// InstallCredentialProvider copies the credential provider from componentsDir into dir and registers it, with its
	// filter, so the sign-in screen shows only Fleet's tile.
	InstallCredentialProvider(componentsDir, dir string) error
	// RemoveCredentialProvider unregisters the credential provider and its filter.
	RemoveCredentialProvider() error
	// PrepareViewAccount creates the hidden account that runs the view, and its profile.
	PrepareViewAccount() error
	// DeleteViewAccount deletes the view's account and its profile.
	DeleteViewAccount() error
	// StartBroker starts the process that runs the view on the sign-in desktop. With prewarm it runs the view once on a
	// hidden desktop and exits, so the sign-in screen doesn't wait for WebView2's first start.
	StartBroker(prewarm bool) (Process, error)
	// NameTaken reports whether a local user, group or well-known account has this name: Windows refuses a new user
	// with any of those names.
	NameTaken(name string) (bool, error)
	// BindMDMEnrollmentToSystem moves Fleet's Windows MDM enrollment to the SYSTEM account. It returns the enrollment's
	// ID, or "" if the device has no Fleet MDM enrollment yet.
	BindMDMEnrollmentToSystem() (enrollmentID string, err error)
	// AllowShiftF10 removes the file that turns off Shift+F10 in Windows setup, which zero-touch packages install.
	AllowShiftF10() error
}

// Process is a started process.
type Process interface {
	// Exited reports whether the process exited.
	Exited() bool
	// Stop ends the process.
	Stop() error
}

// BrokerCommand is fleetd's hidden command that runs the broker.
const BrokerCommand = "windows-sign-in-broker"

// BrokerOptions configure the broker, which runs the view on the sign-in desktop (Windows only).
type BrokerOptions struct {
	// RootDir is fleetd's root directory.
	RootDir string
	// ViewPath is the view executable.
	ViewPath string
	// Prewarm runs the view once on a hidden desktop, loading PrewarmURL, and exits.
	Prewarm    bool
	PrewarmURL string
}

// Runner drives zero-touch setup. Register it as an orbit config receiver.
type Runner struct {
	rootDir       string
	dir           string
	client        Client
	sys           System
	componentsDir func() (string, error)
	setupPageURL  func() (string, error)
	fleetURL      string
	restart       func(reason string)

	mu     sync.Mutex
	config *fleet.OrbitWindowsZeroTouch
	// configReceived is set once Fleet answered: from then on, no zero-touch config means Fleet doesn't hold this host.
	configReceived bool
	started        bool

	// Only used by the loop goroutine.
	state           State
	broker          Process
	brokerStarted   time.Time
	brokerDelay     time.Duration
	brokerNextStart time.Time
	prewarmed       bool
	prewarm         Process
	lastStatusCheck time.Time
	// setupInit is Fleet's answer to starting the setup experience, kept until it's saved.
	setupInit *fleet.SetupExperienceInitResult
	// setupInitAt is when this run started the setup experience.
	setupInitAt time.Time
}

// Options configure a Runner.
type Options struct {
	// RootDir is fleetd's root directory.
	RootDir string
	// FleetURL is the Fleet server URL; the view may always load it.
	FleetURL string
	// ComponentsDir returns the extracted TUF target directory with the credential provider and the view.
	ComponentsDir func() (string, error)
	// SetupPageURL returns the device's setup page URL (My device with setup_only).
	SetupPageURL func() (string, error)
	// Restart restarts fleetd. Zero-touch asks for it when it ends before starting the setup experience: fleetd's
	// regular setup experience only starts at fleetd's start, once zero-touch is no longer on.
	Restart func(reason string)
}

// Decide reports whether zero-touch setup runs on this device: fleetd was built for it (requested) and Windows setup
// was in progress at fleetd's first start. The decision is made once and persisted. While it's true, fleetd asks Fleet to
// hold the host when it enrolls, and doesn't start its regular setup experience.
func Decide(rootDir string, requested bool, sys System) (bool, error) {
	dir := filepath.Join(rootDir, dirName)
	st, err := readState(dir)
	if err != nil {
		return false, err
	}
	if st.Phase == "" {
		inSetup := false
		if requested {
			if inSetup, err = sys.SetupInProgress(); err != nil {
				return false, fmt.Errorf("check windows setup: %w", err)
			}
		}
		st.Phase = PhaseInactive
		if requested && inSetup {
			st.Phase = PhasePreparing
		}
		if err := writeJSON(filepath.Join(dir, stateFile), st); err != nil {
			return false, err
		}
		log.Info().Str("phase", string(st.Phase)).Bool("requested", requested).Msg("windows zero-touch: first start")
	}
	// After setup, and with a state that can't be read, the host isn't to be held again: a runner may still have cleanup
	// to do (see NewRunner), but fleetd enrolls as a regular install.
	return st.Phase != PhaseInactive && st.Phase != PhaseDone && st.Phase != phaseUnreadable, nil
}

// NewRunner returns a Runner, or nil if there's nothing left to do: not a zero-touch device, or setup finished and was
// reported.
func NewRunner(opts Options, client Client, sys System) (*Runner, error) {
	r := &Runner{
		rootDir:       opts.RootDir,
		dir:           filepath.Join(opts.RootDir, dirName),
		client:        client,
		sys:           sys,
		componentsDir: opts.ComponentsDir,
		setupPageURL:  opts.SetupPageURL,
		fleetURL:      opts.FleetURL,
		restart:       opts.Restart,
	}
	st, err := readState(r.dir)
	if err != nil {
		return nil, err
	}
	finished := st.Phase == PhaseDone && (st.CompletedReported || st.Canceled) && st.BoundEnrollmentID != ""
	if st.Phase == "" || st.Phase == PhaseInactive || finished {
		return nil, nil
	}
	r.state = st
	return r, nil
}

// Start runs setup in a goroutine, from fleetd's start: the sign-in screen's gate goes up even if Fleet can't be reached.
func (r *Runner) Start() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.started {
		r.started = true
		go r.loop()
	}
}

// Run receives the orbit config.
func (r *Runner) Run(cfg *fleet.OrbitConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cfg != nil {
		r.config = cfg.WindowsZeroTouch
		r.configReceived = true
	}
	return nil
}

func (r *Runner) currentConfig() (*fleet.OrbitWindowsZeroTouch, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.config, r.configReceived
}

func (r *Runner) loop() {
	for {
		done, err := r.step(time.Now())
		if err != nil {
			log.Error().Err(err).Str("phase", string(r.state.Phase)).Msg("windows zero-touch")
		}
		if done {
			log.Info().Msg("windows zero-touch: finished")
			return
		}
		time.Sleep(loopInterval)
	}
}

// step advances setup by one phase at most. It returns true once there's nothing left to do.
func (r *Runner) step(now time.Time) (bool, error) {
	cfg, received := r.currentConfig()
	if r.state.Phase != PhaseDone {
		switch {
		case cfg != nil && cfg.Status == fleet.WindowsZeroTouchCanceled:
			log.Info().Msg("windows zero-touch: canceled in Fleet")
			return false, r.cancel()
		case received && cfg == nil:
			// The fleet doesn't have zero-touch on (or Fleet is too old for it), so Fleet doesn't hold the host and no
			// sign-in will come. Keeping the gate would lock everyone out.
			log.Info().Msg("windows zero-touch: Fleet doesn't set this host up at the sign-in screen")
			return false, r.cancel()
		}
	}

	switch r.state.Phase {
	case PhasePreparing:
		return false, r.prepare()
	case PhaseSignIn:
		return false, r.signIn(cfg)
	case PhaseSetup:
		return false, r.setup(now)
	case PhaseSetupFailed:
		// Shown until an admin cancels in Fleet, which the check above handles.
		return false, r.keepView()
	case PhaseReady:
		return false, r.ready()
	case PhaseDone:
		return r.finish()
	case PhaseInactive:
		return true, nil
	default:
		// A phase this fleetd doesn't know, saved by a newer one before a downgrade: it can't resume setup, and leaving
		// the sign-in screen components in place would lock everyone out.
		log.Error().Str("phase", string(r.state.Phase)).Msg("windows zero-touch: unknown phase, taking the sign-in screen gate down")
		return false, r.cancel()
	}
}

func (r *Runner) prepare() error {
	componentsDir, err := r.componentsDir()
	if err != nil {
		return fmt.Errorf("sign-in screen components not available yet: %w", err)
	}
	if !r.sys.WebViewRuntimeInstalled() {
		// The sign-in page can't show, and the gate would lock everyone out. Fleet keeps the host held until an admin
		// cancels it there.
		log.Error().Msg("windows zero-touch: the WebView2 runtime isn't installed, setting up without the sign-in screen")
		return r.cancel()
	}
	// Until the sign-in state says otherwise, the credential provider keeps the password fields hidden.
	if err := r.writeSignInState(SignInState{Phase: PhasePreparing}); err != nil {
		return err
	}
	if err := r.sys.InstallCredentialProvider(componentsDir, r.dir); err != nil {
		return fmt.Errorf("install credential provider: %w", err)
	}
	if !r.prewarmed {
		if err := r.sys.PrepareViewAccount(); err != nil {
			return fmt.Errorf("prepare view account: %w", err)
		}
		// Best effort: without it the sign-in page shows up later.
		if p, err := r.sys.StartBroker(true); err != nil {
			log.Error().Err(err).Msg("windows zero-touch: prewarm the sign-in view")
		} else {
			r.prewarm = p
		}
		r.prewarmed = true
	}
	if !r.sys.SignInScreenUp() {
		return nil
	}
	if r.prewarm != nil && !r.prewarm.Exited() {
		// The prewarm's browser holds the view's profile until it exits.
		return nil
	}
	return r.setPhase(PhaseSignIn)
}

func (r *Runner) signIn(cfg *fleet.OrbitWindowsZeroTouch) error {
	r.bindMDMEnrollment()
	switch {
	case cfg == nil || cfg.Status == fleet.WindowsZeroTouchAwaitingSignIn:
		view := ViewConfig{AllowedOrigins: r.allowedOrigins(cfg)}
		if cfg != nil {
			view.URL = cfg.SignInURL
		}
		if err := r.writeViewConfig(view); err != nil {
			return err
		}
		if err := r.writeSignInState(SignInState{Phase: PhaseSignIn, Status: statusSignIn}); err != nil {
			return err
		}
		return r.keepView()
	case cfg.Status == fleet.WindowsZeroTouchReleased || cfg.Status == fleet.WindowsZeroTouchCompleted:
		if cfg.EndUser == nil || cfg.EndUser.IdPUsername == "" {
			return errors.New("released without an end user")
		}
		username, err := r.chooseUsername(cfg.EndUser.IdPUsername)
		if err != nil {
			return err
		}
		r.state.Username = username
		r.state.FullName = cfg.EndUser.FullName
		if r.state.FullName == "" {
			r.state.FullName = FullNameFromIdPUsername(cfg.EndUser.IdPUsername)
		}
		log.Info().Str("username", username).Msg("windows zero-touch: end user signed in, starting setup")
		return r.setPhase(PhaseSetup)
	}
	return nil
}

func (r *Runner) setup(now time.Time) error {
	r.bindMDMEnrollment()
	if !r.state.SetupStarted {
		// Started once per run: starting it again makes Fleet queue every step again, so a failed local write below only
		// retries the write.
		if r.setupInit == nil {
			res, err := r.client.InitiateSetupExperience()
			if err != nil {
				return fmt.Errorf("start setup experience: %w", err)
			}
			log.Info().Bool("enabled", res.Enabled).Msg("windows zero-touch: setup experience started")
			r.setupInit = &res
			r.setupInitAt = now
		}
		// fleetd's regular setup experience start must not run it again once zero-touch is over.
		if err := setupexperience.WriteSetupExperienceStatusFile(r.rootDir, &setupexperience.SetupExperienceInfo{
			TimeInitiated: now, Enabled: r.setupInit.Enabled, TimeFinished: &now,
		}); err != nil {
			return fmt.Errorf("write setup experience status: %w", err)
		}
		r.state.SetupStarted = true
		if err := r.writeState(r.state); err != nil {
			return err
		}
	}
	pageURL, err := r.setupPageURL()
	if err != nil {
		return fmt.Errorf("setup page url: %w", err)
	}
	if err := r.writeViewConfig(ViewConfig{URL: pageURL, AllowedOrigins: r.allowedOrigins(nil)}); err != nil {
		return err
	}
	if err := r.writeSignInState(SignInState{Phase: PhaseSetup, Status: statusSetup, FullName: r.state.FullName}); err != nil {
		return err
	}
	// The progress page is for the end user; setup goes on without it, and the password step comes when it's done.
	if err := r.keepView(); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: show setup progress")
	}

	if now.Sub(r.lastStatusCheck) < statusCheckInterval {
		return nil
	}
	r.lastStatusCheck = now
	status, err := r.client.GetSetupExperienceStatus(false)
	if err != nil {
		return fmt.Errorf("get setup experience status: %w", err)
	}
	result := SetupResult(status)
	if result == setupFinished && r.setupInit != nil && r.setupInit.Enabled && !SetupHasSteps(status) &&
		now.Sub(r.setupInitAt) < setupItemsWait {
		// Fleet queued steps, so an empty status this soon is a stale read: the gate stays until the steps show up.
		return nil
	}
	switch result {
	case setupRunning:
		return nil
	case setupFailed:
		log.Info().Msg("windows zero-touch: a required setup step failed")
		if err := r.writeSignInState(SignInState{Phase: PhaseSetupFailed, Status: statusSetupFailed}); err != nil {
			return err
		}
		return r.setPhase(PhaseSetupFailed)
	default:
		return r.setPhase(PhaseReady)
	}
}

func (r *Runner) ready() error {
	// The view closes, and the broker lifts the lock screen so the end user lands on the password fields. The broker
	// only lifts it once it reads the ready phase after the view closed, so the phase goes first.
	if err := r.writeSignInState(SignInState{
		Phase: PhaseReady, FullName: r.state.FullName, Username: r.state.Username,
	}); err != nil {
		return err
	}
	if err := r.writeViewConfig(ViewConfig{Close: true}); err != nil {
		return err
	}
	if r.broker != nil && !r.broker.Exited() {
		return nil
	}
	// The end user chose a password and signed in.
	if user := r.sys.ConsoleUser(); user == "" || !sameAccount(user, r.state.Username) {
		return nil
	}
	log.Info().Msg("windows zero-touch: end user signed in to Windows")
	return r.setPhase(PhaseDone)
}

func (r *Runner) cancel() error {
	r.state.Canceled = true
	// Best effort: finish stops the broker, and the gate must come down even if the view can't be told to close.
	if err := r.writeViewConfig(ViewConfig{Close: true}); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: close the sign-in view")
	}
	// Without a ready state the credential provider has nothing to offer, and its filter lets every other provider back.
	if err := r.writeSignInState(SignInState{Phase: PhaseDone}); err != nil {
		return err
	}
	if err := r.setPhase(PhaseDone); err != nil {
		return err
	}
	// Once only: the saved phase keeps cancel from running again. The next fleetd start finishes the cleanup.
	if !r.state.SetupStarted && r.restart != nil {
		r.restart("windows zero-touch ended before the setup experience started")
	}
	return nil
}

// finish removes the sign-in screen components and tells Fleet. Once the enrollment is on SYSTEM too, it's done.
func (r *Runner) finish() (bool, error) {
	var errs []error
	// The broker closes the view and gives back what it borrowed (desktop access, the view account's profile) when it
	// sees this; it's only stopped if it doesn't.
	if err := r.writeSignInState(SignInState{Phase: PhaseDone}); err != nil {
		errs = append(errs, err)
	}
	// Both hold the view account's profile, which is deleted below.
	for _, p := range []Process{r.broker, r.prewarm} {
		if p == nil {
			continue
		}
		for deadline := time.Now().Add(brokerExitWait); !p.Exited() && time.Now().Before(deadline); {
			time.Sleep(250 * time.Millisecond)
		}
		if !p.Exited() {
			if err := p.Stop(); err != nil {
				return false, fmt.Errorf("stop sign-in view: %w", err)
			}
		}
	}
	if err := r.sys.RemoveCredentialProvider(); err != nil {
		errs = append(errs, fmt.Errorf("remove credential provider: %w", err))
	}
	if err := r.sys.DeleteViewAccount(); err != nil {
		errs = append(errs, fmt.Errorf("delete view account: %w", err))
	}
	if err := r.sys.AllowShiftF10(); err != nil {
		errs = append(errs, fmt.Errorf("allow shift+f10: %w", err))
	}
	if len(errs) > 0 {
		return false, errors.Join(errs...)
	}
	if !r.state.CompletedReported && !r.state.Canceled {
		if err := r.client.ReportWindowsZeroTouchCompleted(); err != nil {
			return false, fmt.Errorf("report completion: %w", err)
		}
		r.state.CompletedReported = true
		if err := r.writeState(r.state); err != nil {
			return false, err
		}
	}
	// A canceled device may not have an MDM enrollment until someone signs in and fleetd enrolls it.
	r.bindMDMEnrollment()
	return r.state.BoundEnrollmentID != "" && (r.state.CompletedReported || r.state.Canceled), nil
}

// keepView keeps the view's broker running on the sign-in desktop, starting it again if it exited.
func (r *Runner) keepView() error {
	if !r.sys.SignInScreenUp() && r.sys.ConsoleUser() != "" {
		return nil
	}
	if r.broker != nil && !r.broker.Exited() {
		return nil
	}
	now := time.Now()
	if r.broker != nil {
		// It exited on its own while it should show the view.
		r.broker = nil
		if now.Sub(r.brokerStarted) < brokerQuickExit {
			r.brokerDelay = min(max(2*r.brokerDelay, brokerRetryMinDelay), brokerRetryMaxDelay)
		} else {
			r.brokerDelay = 0
		}
		r.brokerNextStart = now.Add(r.brokerDelay)
		log.Error().Dur("retry_in", r.brokerDelay).Msg("windows zero-touch: sign-in view exited")
	}
	if now.Before(r.brokerNextStart) {
		return nil
	}
	p, err := r.sys.StartBroker(false)
	if err != nil {
		r.brokerDelay = min(max(2*r.brokerDelay, brokerRetryMinDelay), brokerRetryMaxDelay)
		r.brokerNextStart = now.Add(r.brokerDelay)
		return fmt.Errorf("start sign-in view: %w", err)
	}
	r.broker, r.brokerStarted = p, now
	return nil
}

// bindMDMEnrollment moves the Windows MDM enrollment to SYSTEM and tells Fleet, once per enrollment. Errors are logged:
// it's retried on every step until it works.
func (r *Runner) bindMDMEnrollment() {
	id, err := r.sys.BindMDMEnrollmentToSystem()
	if err != nil {
		log.Error().Err(err).Msg("windows zero-touch: move mdm enrollment to system")
		return
	}
	if id == "" || id == r.state.BoundEnrollmentID {
		return
	}
	if err := r.client.ReportWindowsMDMBoundToSystem(); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: report mdm enrollment moved to system")
		return
	}
	log.Info().Str("enrollment_id", id).Msg("windows zero-touch: mdm enrollment moved to system")
	r.state.BoundEnrollmentID = id
	if err := r.writeState(r.state); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: save state")
	}
}

func (r *Runner) allowedOrigins(cfg *fleet.OrbitWindowsZeroTouch) []string {
	origins := []string{canonicalOrigin(r.fleetURL)}
	if cfg != nil {
		for _, o := range cfg.AllowedOrigins {
			if o = canonicalOrigin(o); !slices.Contains(origins, o) {
				origins = append(origins, o)
			}
		}
	}
	return origins
}

func (r *Runner) chooseUsername(idpUsername string) (string, error) {
	base := UsernameFromIdPUsername(idpUsername)
	for i := 1; i < 100; i++ {
		name := base
		if i > 1 {
			suffix := fmt.Sprint(i)
			name = truncate(base, maxUsernameLength-len(suffix)) + suffix
		}
		// The credential provider creates the account; a name taken by anyone else isn't used.
		taken, err := r.sys.NameTaken(name)
		if err != nil {
			return "", fmt.Errorf("check local account %q: %w", name, err)
		}
		if _, reserved := reservedUsernames[name]; !taken && !reserved {
			return name, nil
		}
	}
	return "", fmt.Errorf("no free local account name for %q", idpUsername)
}

// setPhase moves to phase p once it's saved, so a restart never resumes a phase the runner didn't act in.
func (r *Runner) setPhase(p Phase) error {
	st := r.state
	st.Phase = p
	if err := r.writeState(st); err != nil {
		return err
	}
	log.Info().Str("from", string(r.state.Phase)).Str("to", string(p)).Msg("windows zero-touch: phase")
	r.state = st
	return nil
}

func readState(dir string) (State, error) {
	var st State
	b, err := os.ReadFile(filepath.Join(dir, stateFile))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return st, nil
	case err != nil:
		return st, fmt.Errorf("read zero-touch state: %w", err)
	}
	if err := json.Unmarshal(b, &st); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: state file can't be read")
		return State{Phase: phaseUnreadable}, nil
	}
	return st, nil
}

func (r *Runner) writeState(st State) error {
	return writeJSON(filepath.Join(r.dir, stateFile), st)
}

func (r *Runner) writeSignInState(st SignInState) error {
	return writeJSON(filepath.Join(r.dir, SignInStateFile), st)
}

func (r *Runner) writeViewConfig(c ViewConfig) error {
	return writeJSON(filepath.Join(r.dir, ViewDir, ViewConfigFile), c)
}

// writeJSON replaces the file atomically, and only when its content changes, so readers polling it see whole files.
func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(path); err == nil && string(old) == string(b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	tmp := path + ".tmp"
	// Flushed before the rename, so a power loss leaves the old file or the new one, not an empty one.
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

// brokerExitWait is how long the broker gets to close the view on its own once the sign-in state says so.
var brokerExitWait = 15 * time.Second

// Status texts the credential provider shows under Fleet's tile while the password fields are hidden.
const (
	statusSignIn      = "Sign in with your company account to set up this computer."
	statusSetup       = "Setting up this computer. This can take a few minutes."
	statusSetupFailed = "Setup couldn't finish. Contact your IT team."
)
