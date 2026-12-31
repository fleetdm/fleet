// Package zerotouch runs Windows zero-touch setup on the device: from Windows setup (OOBE) to the end user's first
// sign-in, with Fleet's sign-in page and setup experience on the Windows sign-in screen.
//
// fleetd installed for zero-touch enrolls during Windows setup, and Fleet holds the host. At the sign-in screen a
// credential provider shows only Fleet's tile with its password fields hidden, and a web view, run by a hidden
// low-privilege account on the sign-in desktop, shows Fleet's end user authentication page. Once the end user signs in with
// the IdP there, Fleet ends the host's hold: fleetd starts the setup experience and shows its progress in the view. When it's
// done, the credential provider asks the end user to choose a password, creates their local account and signs them in.
// fleetd then removes the sign-in screen components. From the sign-in screen on, it moves the Windows MDM enrollment to the
// SYSTEM account, so deleting a user profile can't unenroll the device. A device that didn't enroll in Windows MDM during Windows
// setup enrolls at the sign-in screen, as the account from unattend.xml.
//
// Ctrl+Shift+X at the sign-in screen takes the gate down for good, so IT can sign in another way after a restart. Not while the
// device has no other way: the gate stays, and the tile says why.
package zerotouch

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	setupexperience "github.com/fleetdm/fleet/v4/orbit/pkg/setup_experience"
	"github.com/fleetdm/fleet/v4/orbit/pkg/windows/windowsmdm"
	"github.com/fleetdm/fleet/v4/pkg/retry"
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
	// PhaseSetup: Fleet ended the host's hold; the setup experience runs and the sign-in screen shows its progress.
	PhaseSetup Phase = "setup"
	// PhaseSetupFailed: a required setup step failed. The password fields stay hidden. IT gets in with Ctrl+Shift+X.
	PhaseSetupFailed Phase = "setup_failed"
	// PhaseReady: the credential provider asks the end user to choose a password and creates their account.
	PhaseReady Phase = "ready"
	// PhaseDone: setup finished or ended early, and the sign-in screen components are removed.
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
	// BreakOutFile is written as SYSTEM when someone presses Ctrl+Shift+X at the sign-in screen. Only SYSTEM and
	// Administrators can write the directory, so the view can't.
	BreakOutFile = "break-out"
	// mdmEnrollAttemptFile is there while an MDM enrollment attempt runs, see windowsmdm.ResolveInterruptedAttempt. The setup
	// account, which makes that attempt at the sign-in screen, is an administrator.
	mdmEnrollAttemptFile = "mdm-enroll-attempt"
	// ViewDir holds the view's configuration. Only SYSTEM, Administrators and the view's logon session can read it.
	ViewDir = "view"
	// ViewConfigFile is the view's configuration in ViewDir.
	ViewConfigFile = "view.json"

	// ViewExecutable and CredentialProviderDLL are the files in the TUF target's directory (update.WindowsSignInTarget).
	ViewExecutable        = "fleet-sign-in-view.exe"
	CredentialProviderDLL = "fleet_credential_provider.dll" //nolint:gosec // G101 false positive: a file name, not a credential

	loopInterval        = 2 * time.Second
	waitingLoopInterval = time.Minute
	statusCheckInterval = 5 * time.Second
	// setupItemsWait is how long after starting the setup experience an empty status still means its steps aren't visible
	// yet (a read replica behind the write that queued them), not that there's nothing to do.
	setupItemsWait = time.Minute
	// signInScreenCheckMaxWaits is how many steps the sign-in screen check may hold the sign-in step back.
	signInScreenCheckMaxWaits = 10
	// setupElapsedSaveInterval is how often the time setup has run is saved, for the next run after a restart.
	setupElapsedSaveInterval = time.Minute
	// webViewInstallRetry is how long after a WebView2 install attempt (download, check, run) ends the next one starts while the
	// runtime is still missing or too old, which also gives Edge Update time to finish. On a test device an attempt took about a
	// minute.
	webViewInstallRetry = 5 * time.Minute

	// A broker that exits soon after it started (the view keeps crashing) is started again after a growing delay.
	brokerQuickExit     = time.Minute
	brokerRetryMinDelay = 5 * time.Second
	brokerRetryMaxDelay = 5 * time.Minute

	// A report of the MDM enrollment's account that failed is sent again after a growing delay.
	reportRetryMinDelay = 10 * time.Second
	reportRetryMaxDelay = 10 * time.Minute
	// keptReportGiveUp is how long a reset that kept the device's accounts keeps trying to tell Fleet of a moved MDM enrollment.
	// Fleet answers 400 until it links the new enrollment to the host: it asks for a refetch to link it, normally minutes, and if
	// that fails, links it at the host's next detail queries (osquery_detail_update_interval, 1 hour by default).
	keptReportGiveUp = time.Hour

	// An MDM enrollment as the setup account that failed is tried again after a growing delay.
	mdmEnrollRetryMinDelay = time.Minute
	mdmEnrollRetryMaxDelay = 10 * time.Minute
	// mdmEnrollTimeLimit is how long that enrollment may run. With nobody signed in, Windows returns from the call 2 minutes after
	// the device is enrolled.
	mdmEnrollTimeLimit = 10 * time.Minute

	// noAccountNoticeTime is how long the tile says why Ctrl+Shift+X didn't take the gate down, before the view comes back.
	noAccountNoticeTime = 30 * time.Second

	// Before the sign-in page, fleetd's update check is tried again this often until one gets through: the device usually
	// starts offline, and the end user connects it during Windows setup.
	updateCheckInterval = 10 * time.Second
	// updateGateLimit is how long the sign-in page waits for that check, and for the update it finds, once Fleet answered.
	// After it, setup goes on with this version.
	updateGateLimit = 5 * time.Minute
	// updateHoldLimit is how long one run of fleetd holds its updates back for a setup in progress. It covers the longest
	// setup Fleet allows, plus time at the sign-in page and the password step. A device left there takes updates again
	// after it: an update is the only remote fix for one that's stuck.
	updateHoldLimit = fleet.WindowsZeroTouchSetupTimeLimit + time.Hour
	// keepAwakeLimit is how long one run of fleetd keeps the computer awake for a setup. Fleet ends one sooner, unless it's out of
	// reach: the laptop then isn't kept awake for good.
	keepAwakeLimit = updateHoldLimit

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
	// SetupStarted is set once fleetd started the setup experience after the sign-in, and SetupEnabled is whether Fleet
	// queued steps for it: an empty status right after the start doesn't mean setup finished, also after a restart.
	SetupStarted bool `json:"setup_started,omitempty"`
	SetupEnabled bool `json:"setup_enabled,omitempty"`
	// SetupElapsed is how long setup had run when last saved. Each run counts on its monotonic clock, not the wall clock,
	// which can jump on a new device, for example at its first time sync after a restart.
	SetupElapsed time.Duration `json:"setup_elapsed,omitempty"`
	// EndedEarly is set when setup ended before the end user's first sign-in, without Ctrl+Shift+X: the host was deleted in Fleet
	// after the IdP sign-in, Fleet doesn't hold a host someone already signed in to, or the sign-in screen can't work on this
	// device.
	EndedEarly bool `json:"ended_early,omitempty"`
	// BrokeOut is set when someone pressed Ctrl+Shift+X at the sign-in screen. Fleet isn't told: anyone holding the device can
	// press it.
	BrokeOut bool `json:"broke_out,omitempty"`
	// CompletedReported is set once Fleet knows setup finished.
	CompletedReported bool `json:"completed_reported,omitempty"`
	// FailedReported is set once Fleet knows setup failed, so it canceled the steps still pending.
	FailedReported bool `json:"failed_reported,omitempty"`
	// BoundEnrollmentID is the Windows MDM enrollment fleetd moved to SYSTEM and reported to Fleet, or stopped reporting.
	BoundEnrollmentID string `json:"bound_enrollment_id,omitempty"`
	// MovedEnrollmentID is the Windows MDM enrollment fleetd found on SYSTEM or moved there, saved before Fleet is told: a report
	// that didn't get through is retried after a restart, and a power loss that undoes the move is caught.
	MovedEnrollmentID string `json:"moved_enrollment_id,omitempty"`
	// SetupAccountDeleted is set once the account from unattend.xml is gone, after Windows setup.
	SetupAccountDeleted bool `json:"setup_account_deleted,omitempty"`
	// KeptUser is set, with the inactive phase, when a reset kept the device's accounts: zero-touch doesn't run, and only the
	// setup account the reset's answer file creates is retired. Set earlier while the setup account's MDM enrollment still has to
	// move: from then on only that enrollment moves, also after Ctrl+Shift+X.
	KeptUser bool `json:"kept_user,omitempty"`
	// AfterReset is set at the first start when fleetd's answer file was already in the reset folder: only then can accounts
	// on the device be ones a reset kept.
	AfterReset bool `json:"after_reset,omitempty"`
	// FleetHeld is set once Fleet holds this install for the sign-in, so the MDM enrollment is moved to SYSTEM also while
	// Fleet can't be reached, and osquery starts.
	FleetHeld bool `json:"fleet_held,omitempty"`
	// SignInPageShown is set while the view has Fleet's sign-in page. The view's own config doesn't tell: it loses the URL
	// while Fleet can't be reached, and the view keeps its page.
	SignInPageShown bool `json:"sign_in_page_shown,omitempty"`
	// Finished is set once nothing is left to do.
	Finished bool `json:"finished,omitempty"`
}

// ended reports whether setup ended before the end user's first sign-in, so Fleet isn't told it completed.
func (st State) ended() bool {
	return st.EndedEarly || st.BrokeOut
}

// SignInScreenCheck is what System.ReloadSignInScreen found.
type SignInScreenCheck int

const (
	// SignInScreenReady means the sign-in screen has the credential provider, or started after it was registered and loads it.
	SignInScreenReady SignInScreenCheck = iota
	// SignInScreenStarting means the sign-in screen started too recently to tell.
	SignInScreenStarting
	// SignInScreenReloaded means the sign-in screen didn't load the credential provider and was ended, for Winlogon to start one
	// that does.
	SignInScreenReloaded
)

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
	// LatestURL is Fleet's current sign-in link. URL keeps the view's page when only the sign-in error changed; a view that
	// knows the end user is still on that page, not at the IdP, shows LatestURL instead, so the new error shows at once.
	LatestURL string `json:"latest_url,omitempty"`
	// AllowedOrigins are the origins the view may navigate to.
	AllowedOrigins []string `json:"allowed_origins,omitempty"`
	// Close asks the view to close (setup is done).
	Close bool `json:"close,omitempty"`
	// Waiting asks the view for its waiting page, also after it showed another: Fleet doesn't hold the host, so no sign-in
	// page can work. Without it, a view keeps its page while URL is empty, as when fleetd restarts during the sign-in.
	Waiting bool `json:"waiting,omitempty"`
	// Updating asks the view for its updating page while it has no page to show: fleetd checks for its own update before the
	// sign-in page.
	Updating bool `json:"updating,omitempty"`
}

// Client is what zero-touch needs from Fleet.
type Client interface {
	InitiateSetupExperience() (fleet.SetupExperienceInitResult, error)
	GetSetupExperienceStatus(resetFailedSetupSteps bool) (*fleet.SetupExperienceStatusPayload, error)
	ReportWindowsMDMEnrollmentAccount(accountSID string) error
	ReportWindowsZeroTouchResult(status fleet.WindowsZeroTouchStatus) error
}

// System is what zero-touch needs from Windows.
type System interface {
	// SetupInProgress reports whether Windows setup (OOBE) is still running.
	SetupInProgress() (bool, error)
	// ResetPending reports whether the device was reset with fleetd's answer file and its setup account is still there.
	ResetPending() (bool, error)
	// ResetArmed reports whether fleetd's answer file is in the reset folder: an earlier fleetd set this device up, so this
	// start follows a reset.
	ResetArmed() (bool, error)
	// KeptUser reports whether an account someone can sign in with has a profile on the device, other than Windows' own and
	// zero-touch's: a reset that kept the user's files kept their accounts too.
	KeptUser() (bool, error)
	// RunsEmulated reports whether fleetd is an x64 build running on an Arm device, where the sign-in screen can't load the x64
	// credential provider the package bundles.
	RunsEmulated() (bool, error)
	// WebViewRuntimeVersion is the installed WebView2 runtime's version, or "" if there's none or it can't be read.
	WebViewRuntimeVersion() string
	// SignInScreenUp reports whether Windows setup finished and the sign-in screen is up with nobody signed in.
	SignInScreenUp() bool
	// ConsoleUser is the user signed in at the console, or "".
	ConsoleUser() string
	// InstallCredentialProvider copies the credential provider from componentsDir into dir and registers it, with its
	// filter, so the sign-in screen shows only Fleet's tile.
	InstallCredentialProvider(componentsDir, dir string) error
	// RemoveCredentialProvider unregisters the credential provider and its filter.
	RemoveCredentialProvider() error
	// ReloadSignInScreen ends the console's LogonUI if it started before this run registered the credential provider, didn't load
	// it, and nobody is signed in, so Winlogon starts one that loads it.
	ReloadSignInScreen() (SignInScreenCheck, error)
	// PrepareViewAccount creates the hidden account that runs the view, and its profile.
	PrepareViewAccount() error
	// DeleteViewAccount deletes the view's account and its profile.
	DeleteViewAccount() error
	// StartWebViewInstall downloads Microsoft's WebView2 bootstrapper, checks its signature, and runs it silently as fleetd's
	// account, all in the background; the process covers the three. The bootstrapper downloads and installs the current
	// runtime.
	StartWebViewInstall() (Process, error)
	// ViewAccountExists reports whether the view's account is there. One with another description isn't it.
	ViewAccountExists() (bool, error)
	// StartBroker starts the process that runs the view on the sign-in desktop. With prewarm it runs the view once on a
	// hidden desktop and exits, so the sign-in screen doesn't wait for WebView2's first start.
	StartBroker(prewarm bool) (Process, error)
	// NameTaken reports whether a local user, group or well-known account has this name: Windows refuses a new user
	// with any of those names.
	NameTaken(name string) (bool, error)
	// ResolveInterruptedMDMEnrollAttempt resolves an MDM enrollment attempt whose record at recordPath outlived it, see
	// windowsmdm.ResolveInterruptedAttempt. pending reports that it isn't known yet what became of the enrollment Windows was making.
	ResolveInterruptedMDMEnrollAttempt(recordPath string) (pending bool, err error)
	// SignInAccountExists reports whether someone could sign in to Windows without zero-touch: with an enabled local account that
	// isn't Windows' own or zero-touch's, or on a device joined to a domain or to Entra ID.
	SignInAccountExists() (bool, error)
	// BindMDMEnrollmentToSystem moves Fleet's Windows MDM enrollment to the SYSTEM account. It returns the enrollment's
	// ID, or "" if the device has no Fleet MDM enrollment yet.
	BindMDMEnrollmentToSystem() (enrollmentID string, err error)
	// AllowShiftF10 removes the file that turns off Shift+F10 in Windows setup, which zero-touch packages install.
	AllowShiftF10() error
	// ChangeSetupAccountPassword sets a random password that isn't saved on the account from unattend.xml (SetupAccountName
	// with SetupAccountDescription). It reports false if there's no such account yet.
	ChangeSetupAccountPassword() (bool, error)
	// DeleteSetupAccount deletes the account from unattend.xml, its profile and the registry entry that hides it. An account
	// that's missing, or that has another description, is left as it is.
	DeleteSetupAccount() error
	// SetupAccountExists reports whether the account from unattend.xml is there. One with another description isn't it.
	SetupAccountExists() (bool, error)
	// EnrollMDM enrolls the device in Fleet's Windows MDM from fleetd's own process, which runs as SYSTEM.
	EnrollMDM(args windowsmdm.EnrollmentArgs) error
	// EnrollMDMAsSetupAccount starts the same enrollment in a process that runs as the account from unattend.xml.
	EnrollMDMAsSetupAccount(args windowsmdm.EnrollmentArgs) (Process, error)
	// FleetMDMEnrollment reports whether the device has a Fleet MDM enrollment, and whether it belongs to the account from
	// unattend.xml.
	FleetMDMEnrollment() (enrolled, asSetupAccount bool, err error)
	// MDMEnrollmentOnSystem reports whether the device's Fleet MDM enrollment is tied to SYSTEM, also halfway.
	MDMEnrollmentOnSystem() (bool, error)
	// KeepAwake keeps the computer from going to sleep when idle, until stop is called or limit passes.
	KeepAwake(limit time.Duration) (stop func())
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

// MDMEnrollCommand is fleetd's hidden command that enrolls the device in Windows MDM. fleetd starts it as the setup account.
const MDMEnrollCommand = "windows-mdm-enroll"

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

	disableSetupExperience     bool
	removeDownloadedComponents func() error
	checkForUpdates            func() (bool, error)
	restartAfterHold           func()

	mu     sync.Mutex
	config *fleet.OrbitWindowsZeroTouch
	// configReceived is set once Fleet answered: from then on, no zero-touch config means Fleet doesn't hold this host.
	configReceived bool
	started        bool
	// released is set once zero-touch no longer holds the sign-in screen.
	released atomic.Bool
	// held is set once Fleet holds this host for zero-touch, before a restart too.
	held atomic.Bool
	// asksForHold is set while fleetd's enrollments ask Fleet to hold this host, see AsksForHold.
	asksForHold atomic.Bool
	// inReady is set while the password step is open, where the credential provider creates the account between two steps.
	inReady atomic.Bool
	// holdsUpdates is set while fleetd's updates wait for setup, see HoldsUpdates.
	holdsUpdates atomic.Bool
	// mayEnrollAsSetupAccount is set while an MDM enrollment that Windows refused can run as the setup account, see EnrollInMDM.
	mayEnrollAsSetupAccount atomic.Bool
	// mdmEnrollRequest is the MDM enrollment that Windows refused. EnrollInMDM leaves it here for the runner's goroutine (see loop),
	// which makes it as the setup account. Guarded by mu.
	mdmEnrollRequest *windowsmdm.EnrollmentArgs
	// mdmEnrollMu is held during SYSTEM's MDM enrollment attempt and setupAccountEnrolls is set during the setup account's:
	// SYSTEM's first removes an enrollment that Windows never finished, which is what one that's being made looks like.
	mdmEnrollMu         sync.Mutex
	setupAccountEnrolls atomic.Bool
	// updateHoldDeadline is updateHoldUntil in Unix nanoseconds, for HoldsUpdates.
	updateHoldDeadline atomic.Int64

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
	// setupClock is when this run started counting setup time, and setupClockBase how long setup had run by then.
	setupClock     time.Time
	setupClockBase time.Duration
	// viewAccountReady is set once this run prepared the view account.
	viewAccountReady bool
	// providerInstalled is set once this run installed the credential provider, and cleared when it's removed.
	providerInstalled bool
	// signInScreenChecked is set once this run checked that the sign-in screen has the credential provider, and
	// signInScreenCheckWaits counts the steps the check held the sign-in step back.
	signInScreenChecked    bool
	signInScreenCheckWaits int
	// waitingForFleetLogged is set once this run logged that Fleet's status doesn't let the sign-in step go on yet.
	waitingForFleetLogged bool
	// notHeld is set while Fleet doesn't hold this host before the IdP sign-in, so the change is logged once.
	notHeld bool
	// heldUnsaved is set while Fleet holds this install but saving FleetHeld failed. It's retried on every step.
	heldUnsaved bool
	// setupAccountPasswordChanged is set once this run changed the setup account's password. It isn't saved: Windows can
	// apply unattend.xml again after a restart.
	setupAccountPasswordChanged bool
	// setupAccountChecked is set once this run made sure that a setup account saved as deleted is gone, or found it back.
	setupAccountChecked bool
	// cleanedUp is set once this run removed the sign-in screen components, and leftoversRemoved once it deleted what they no
	// longer need: files and the view account.
	cleanedUp        bool
	leftoversRemoved bool
	shiftF10Allowed  bool
	// webViewReady is set once this run found a usable WebView2 runtime: a registry read failing later mustn't take the sign-in
	// page away. webViewWaitLogged is set once this run logged that it waits for one.
	webViewReady, webViewWaitLogged bool
	// webViewInstall is the WebView2 install this run started, and webViewInstallNext when the next attempt may start.
	webViewInstall     Process
	webViewInstallNext time.Time
	// noAccountNoticeUntil is until when the tile says why Ctrl+Shift+X didn't take the gate down, and noAccountNotice whether it
	// does in this step.
	noAccountNoticeUntil time.Time
	noAccountNotice      bool
	// brokerBrokeOut is set when the broker exits for a Ctrl+Shift+X that didn't take the gate down.
	brokerBrokeOut bool
	// reportDelay and reportNextAttempt pace reports of the MDM enrollment's account that Fleet refused or didn't get.
	reportDelay       time.Duration
	reportNextAttempt time.Time
	// reportingEnrollmentID is the enrollment that reportDelay and reportNextAttempt are for, and reportFailingSince when its
	// report first failed.
	reportingEnrollmentID string
	reportFailingSince    time.Time
	// seenEnrollmentID is the MDM enrollment this run last found on the device; enrollmentChecked is whether this run has looked.
	seenEnrollmentID  string
	enrollmentChecked bool
	// mdmAttemptPending is set while it isn't known what became of the enrollment that an interrupted attempt was making.
	// mdmResolveDelay and mdmResolveNextAttempt pace trying again after a failure.
	mdmAttemptPending     bool
	mdmResolveDelay       time.Duration
	mdmResolveNextAttempt time.Time
	// mdmEnrollment is the MDM enrollment running as the setup account, and mdmEnrollmentStarted when it started.
	mdmEnrollment        Process
	mdmEnrollmentStarted time.Time
	// mdmEnrollDelay and mdmEnrollNextAttempt pace MDM enrollments as the setup account that failed.
	mdmEnrollDelay       time.Duration
	mdmEnrollNextAttempt time.Time
	// failedReportDelay and failedReportNextAttempt pace reports of a failed setup that Fleet refused or didn't get.
	failedReportDelay       time.Duration
	failedReportNextAttempt time.Time
	// update is how far this run of fleetd is with its update check before the sign-in page.
	update updateState
	// updateCheck is the update check under way, if any, and updateCheckNext when the next one may start.
	updateCheck     chan updateCheckResult
	updateCheckNext time.Time
	// updateGateStarted is when Fleet first answered in this run: the sign-in page's wait for the update check counts from it.
	updateGateStarted time.Time
	// signInPageShown is set while the view has Fleet's sign-in page.
	signInPageShown bool
	// updateHoldUntil is when this run stops holding fleetd's updates back. It's set when the hold first begins and never
	// moved: a hold that lapses for a moment mustn't start the limit again.
	updateHoldUntil time.Time
	// stopKeepAwake ends keeping the computer awake for the setup in progress. Nil outside of setup.
	stopKeepAwake func()
}

type updateState int

const (
	updateChecking updateState = iota
	// updateSettled: this run of fleetd knows it's the latest version, or gave up finding out.
	updateSettled
	// updateRestarting: an update asked for fleetd's restart, and the sign-in page waits for the new version.
	updateRestarting
)

type updateCheckResult struct {
	updated bool
	err     error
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
	// DisableSetupExperience skips the setup experience after the IdP sign-in, as fleetd's flag of that name does.
	DisableSetupExperience bool
	// RemoveDownloadedComponents deletes the sign-in screen components' TUF target and stops its updates, once setup is over.
	RemoveDownloadedComponents func() error
	// CheckForUpdates checks for fleetd's updates and installs them, and reports whether it installed any. Nil if fleetd
	// doesn't update itself. The check at fleetd's start doesn't count: it runs before the sign-in screen components are
	// registered for updates.
	CheckForUpdates func() (bool, error)
	// RestartAfterHold has fleetd restart once updates are no longer held, for an update CheckForUpdates installed that
	// zero-touch didn't restart for.
	RestartAfterHold func()
}

// errSetupUnknown is Decide's error while Windows can't tell whether its setup is in progress.
var errSetupUnknown = errors.New("windows setup state unknown")

// ErrStopped is the error of DecideWhenKnown and InstallKeyWhenSaved when fleetd was told to stop while they waited.
var ErrStopped = errors.New("stopped while waiting for windows zero-touch")

// DecideWhenKnown calls Decide until Windows can tell whether its setup is in progress, which it can't always do early in
// Windows setup. Carrying on without the decision would enroll a zero-touch device as a regular install: Fleet holds a
// host only when it enrolls, so the device would wait at the sign-in screen for a sign-in page that never comes.
// After maxWait, a check that still fails counts as setup in progress, so the device enrolls instead of waiting unseen.
// It returns ErrStopped once stop is closed.
func DecideWhenKnown(rootDir string, requested bool, sys System, retryInterval, maxWait time.Duration,
	stop <-chan struct{},
) (bool, error) {
	waitEnded := time.After(maxWait)
	for failures := 0; ; failures++ {
		active, err := Decide(rootDir, requested, sys)
		if !errors.Is(err, errSetupUnknown) {
			if failures > 0 {
				log.Info().Int("failed_checks", failures).Msg("windows zero-touch: decided after failed windows setup checks")
			}
			return active, err
		}
		if failures == 0 {
			log.Error().Err(err).Dur("retry_interval", retryInterval).Dur("max_wait", maxWait).Msg("windows zero-touch: " +
				"waiting to enroll until windows can tell whether its setup is in progress")
		}
		select {
		case <-stop:
			return false, ErrStopped
		case <-waitEnded:
			sys = setupAssumed{sys}
		case <-time.After(retryInterval):
		}
	}
}

// setupAssumed is a System whose failed setup checks count as setup in progress, as a failed reset check does in Decide.
type setupAssumed struct{ System }

func (s setupAssumed) SetupInProgress() (bool, error) {
	return assumeSetup(s.System.SetupInProgress, "windows zero-touch: check windows setup, going on with zero-touch")
}

func (s setupAssumed) ResetPending() (bool, error) {
	return assumeSetup(s.System.ResetPending, "windows zero-touch: check for a reset, going on with zero-touch")
}

func assumeSetup(check func() (bool, error), msg string) (bool, error) {
	inSetup, err := check()
	if err != nil {
		log.Error().Err(err).Msg(msg)
		return true, nil
	}
	return inSetup, nil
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
				return false, fmt.Errorf("%w: check windows setup: %w", errSetupUnknown, err)
			}
			// After a reset fleetd installs at the first boot, so Windows setup may have ended before it starts.
			if !inSetup {
				if inSetup, err = sys.ResetPending(); err != nil {
					return false, fmt.Errorf("%w: check for a reset: %w", errSetupUnknown, err)
				}
			}
			if inSetup {
				// Only after a reset: a first deployment's image may hold IT's own accounts. A failed check goes on
				// with zero-touch: a regular install would leave a reset device that kept no accounts with nobody able
				// to sign in, while a kept account still gets in after Ctrl+Shift+X.
				if st.AfterReset, err = sys.ResetArmed(); err != nil {
					log.Error().Err(err).Msg("windows zero-touch: check for a reset, going on with zero-touch")
					st.AfterReset = false
				}
				if st.AfterReset {
					if st.KeptUser, err = sys.KeptUser(); err != nil {
						log.Error().Err(err).Msg("windows zero-touch: check for kept accounts, " +
							"going on with zero-touch")
						st.KeptUser = false
					}
				}
			}
		}
		st.Phase = PhaseInactive
		if st.KeptUser {
			log.Info().Msg("windows zero-touch: a reset kept this device's accounts, so zero-touch doesn't run")
		} else if requested && inSetup {
			st.Phase = PhasePreparing
			// Only Windows on Arm emulates x64, and it always has the API behind this check, so a failed check goes on.
			if emulated, err := sys.RunsEmulated(); err != nil {
				log.Warn().Err(err).Msg("windows zero-touch: check the device's processor")
			} else if emulated {
				log.Error().Msg("windows zero-touch: an x64 package can't set up an Arm device at the sign-in screen, build it with " +
					"--arch=arm64; continuing as a regular install")
				st.Phase = PhaseInactive
			}
		}
		if err := writeJSON(filepath.Join(dir, stateFile), st); err != nil {
			return false, err
		}
		log.Info().Str("phase", string(st.Phase)).Bool("requested", requested).Msg("windows zero-touch: first start")
	}
	if requested && (st.Phase == PhaseInactive || st.Finished) {
		// The zero-touch package turns off Shift+F10 for Windows setup, and only a running zero-touch setup turns it back on. A
		// finished one doesn't run again when the package is reinstalled.
		if err := sys.AllowShiftF10(); err != nil {
			return false, fmt.Errorf("allow shift+f10: %w", err)
		}
	}
	// After setup, and with a state that can't be read, the host isn't to be held again: a runner may still have cleanup
	// to do (see NewRunner), but fleetd enrolls as a regular install.
	return st.Phase != PhaseInactive && st.Phase != PhaseDone && st.Phase != phaseUnreadable, nil
}

// NewRunner returns a Runner, or nil if there's nothing left to do: not a zero-touch device, or setup finished, was reported, and
// the accounts it deleted aren't back.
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

		disableSetupExperience:     opts.DisableSetupExperience,
		removeDownloadedComponents: opts.RemoveDownloadedComponents,
		checkForUpdates:            opts.CheckForUpdates,
		restartAfterHold:           opts.RestartAfterHold,
	}
	if opts.CheckForUpdates == nil {
		r.update = updateSettled
	}
	st, err := readState(r.dir)
	if err != nil {
		return nil, err
	}
	if st.Finished {
		removeWebViewDir(r.dir)
	}
	if st.Phase == "" || (st.Phase == PhaseInactive && !st.KeptUser) || (st.Finished && !accountsBack(sys)) {
		return nil, nil
	}
	r.state = st
	switch {
	case st.Phase == PhaseSignIn && st.SignInPageShown:
		// A fleetd that restarted while the end user had the sign-in page doesn't take the page away to check for updates.
		r.update, r.signInPageShown = updateSettled, true
	case st.Phase == PhaseSignIn:
		// Before the sign-in page, a restart may follow an update of the credential provider, whichever update check restarted
		// fleetd for it. Preparing again registers it and restarts a sign-in screen that has the earlier one loaded.
		r.state.Phase = PhasePreparing
	}
	r.held.Store(st.FleetHeld)
	r.released.Store(st.Phase == PhaseDone || st.Phase == PhaseInactive)
	r.asksForHold.Store(r.wantsHold())
	// If fleetd last stopped during an MDM enrollment attempt, find out what became of it before fleetd can enroll again.
	r.resolveInterruptedMDMEnrollAttempt(time.Now())
	return r, nil
}

// accountsBack reports whether an account that a finished setup deleted is there again: Windows can lose the deletion in a power loss
// right after it, while fleetd's saved state is kept. An account that can't be checked counts as back, for the runner to try again.
func accountsBack(sys System) bool {
	for _, exists := range []func() (bool, error){sys.SetupAccountExists, sys.ViewAccountExists} {
		back, err := exists()
		if err != nil {
			log.Warn().Err(err).Msg("windows zero-touch: check for accounts left from setup")
		}
		if back || err != nil {
			return true
		}
	}
	return false
}

// ComponentsNeeded reports whether setup still needs the sign-in screen components, so fleetd keeps them updated.
func (r *Runner) ComponentsNeeded() bool {
	return r.state.Phase != PhaseDone && r.state.Phase != PhaseInactive
}

// SignInScreenReleased reports whether zero-touch no longer holds the sign-in screen: setup finished or ended early.
func (r *Runner) SignInScreenReleased() bool {
	return r.released.Load()
}

// FleetWorkMayRun reports whether osquery and the work Fleet sends may run: Fleet holds the host, or zero-touch released the
// sign-in screen. Fleet doesn't hold a host that osquery enrolled first, so a host that isn't held yet keeps osquery off until IT
// deletes it in Fleet.
func (r *Runner) FleetWorkMayRun() bool {
	return r.held.Load() || r.released.Load()
}

// AsksForHold reports whether fleetd's enrollments still ask Fleet to hold this host. Not once zero-touch ended or the password
// step created the end user's account: Fleet would hold a host IT deletes after that as a new host, with nobody to sign in.
func (r *Runner) AsksForHold() bool {
	if !r.asksForHold.Load() {
		return false
	}
	// The account can be created after the last step and before an enrollment reads this. Only the file: r.state belongs to
	// the step loop.
	if r.inReady.Load() {
		if _, err := os.Stat(filepath.Join(r.dir, AccountFile)); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

// HoldsUpdates reports whether fleetd's periodic updates wait: an update restarts fleetd, and the end user is at the sign-in
// page, in the setup experience or at the password step. Not on a device that's waiting for Fleet or whose setup failed, except
// while the setup account's MDM enrollment runs.
func (r *Runner) HoldsUpdates() bool {
	// The limit is checked here too: a step loop that's stuck mustn't keep an update from fixing it.
	return r.holdsUpdates.Load() && time.Now().UnixNano() < r.updateHoldDeadline.Load()
}

// EnrollInMDM enrolls the device in Fleet's Windows MDM, for fleetd's config receiver. Windows refuses the call from SYSTEM while
// nobody is signed in, as at the sign-in screen. Then the runner's own goroutine (see loop) makes the same call from a process
// that runs as the setup account. This still returns an error, so the receiver calls again on every config until Fleet sees the
// device enrolled.
func (r *Runner) EnrollInMDM(args windowsmdm.EnrollmentArgs) error {
	r.mdmEnrollMu.Lock()
	defer r.mdmEnrollMu.Unlock()
	if r.setupAccountEnrolls.Load() {
		return errors.New("the mdm enrollment as the zero-touch setup account is still running")
	}
	args.AttemptRecordPath = filepath.Join(r.dir, mdmEnrollAttemptFile)
	err := r.sys.EnrollMDM(args)
	if !errors.Is(err, windowsmdm.ErrNoSignedInUser) || !r.mayEnrollAsSetupAccount.Load() {
		return err
	}
	r.mu.Lock()
	r.mdmEnrollRequest = &args
	r.mu.Unlock()
	return fmt.Errorf("%w, so fleetd enrolls as the zero-touch setup account", err)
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

// FleetWontHold tells the runner what a config without zero-touch would: Fleet refused the enrollment until the end user
// authenticates, which it never asks of a host it holds, so no config comes. A config from before, when Fleet held the host,
// no longer applies: the host was deleted in Fleet.
func (r *Runner) FleetWontHold() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.config, r.configReceived = nil, true
}

// webViewUsable reports whether the WebView2 runtime is new enough for the sign-in view. Once it is, it stays so for this run.
func (r *Runner) webViewUsable() bool {
	if r.webViewReady {
		return true
	}
	version := r.sys.WebViewRuntimeVersion()
	if !webViewVersionUsable(version) {
		if !r.webViewWaitLogged {
			log.Info().Str("version", version).Str("minimum", minWebViewVersion).
				Msg("windows zero-touch: the WebView2 runtime is missing or too old for the sign-in page, waiting for it")
			r.webViewWaitLogged = true
		}
		return false
	}
	if r.webViewWaitLogged {
		log.Info().Str("version", version).Msg("windows zero-touch: the WebView2 runtime is usable now")
	}
	r.webViewReady = true
	return true
}

// installWebView starts a WebView2 install while Fleet holds the host (the network is up then), unless one runs, and again
// webViewInstallRetry after the last attempt ended while the runtime stays missing or too old. After a restart it tries again at once:
// a bootstrapper still running from before holds its file, so a second one can't start.
func (r *Runner) installWebView(now time.Time) {
	if !r.state.FleetHeld || r.notHeld {
		return
	}
	if r.webViewInstall != nil {
		if !r.webViewInstall.Exited() {
			return
		}
		// On a slow link an attempt can take longer than webViewInstallRetry.
		r.webViewInstall, r.webViewInstallNext = nil, now.Add(webViewInstallRetry)
	}
	if now.Before(r.webViewInstallNext) {
		return
	}
	// Also when it doesn't start, so a failing start is retried at the same pace.
	r.webViewInstallNext = now.Add(webViewInstallRetry)
	p, err := r.sys.StartWebViewInstall()
	if err != nil {
		log.Error().Err(err).Msg("windows zero-touch: start the WebView2 install")
		return
	}
	log.Info().Msg("windows zero-touch: installing the WebView2 runtime")
	r.webViewInstall = p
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
		if r.state.Finished || (r.cleanedUp && r.state.SetupAccountDeleted) {
			// Only accounts that are back are left, or the MDM enrollment, which can take as long as the device has no MDM
			// enrollment fleetd can move (none yet, or an Entra ID one).
			time.Sleep(waitingLoopInterval)
			continue
		}
		time.Sleep(loopInterval)
	}
}

// step advances setup by one phase at most. It returns true once there's nothing left to do.
func (r *Runner) step(now time.Time) (bool, error) {
	defer func() {
		if r.state.Phase == PhaseDone || r.state.Phase == PhaseInactive {
			r.released.Store(true)
		}
		r.asksForHold.Store(r.wantsHold())
		r.inReady.Store(r.state.Phase == PhaseReady)
		r.holdsUpdates.Store(r.wantsUpdatesHeld(now))
		r.mayEnrollAsSetupAccount.Store(r.canEnrollAsSetupAccount())
		r.saveSignInPageShown()
		r.keepAwake()
	}()
	cfg, received := r.currentConfig()
	r.resolveInterruptedMDMEnrollAttempt(now)
	// Setup finished before this run, which only deletes the accounts that are back.
	if r.state.Finished {
		r.moveEnrollmentAgain()
		r.retireSetupAccount()
		return r.cleanUp()
	}
	// Before anything that can fail in this step: the password in unattend.xml must stop working as soon as possible.
	r.retireSetupAccount()
	// A hold starts awaiting the sign-in, so before this install was held any other status is an earlier install's, which Fleet
	// keeps and sends although it didn't hold this one: setting_up after it, with its end user, would skip this one's sign-in.
	if cfg != nil && !r.state.FleetHeld && cfg.Status != fleet.WindowsZeroTouchAwaitingSignIn {
		cfg = nil
	}
	if cfg != nil && (!r.state.FleetHeld || r.heldUnsaved) {
		r.state.FleetHeld = true
		r.held.Store(true)
		err := r.writeState(r.state)
		if err != nil {
			log.Error().Err(err).Msg("windows zero-touch: save state")
		}
		r.heldUnsaved = err != nil
	}

	if r.state.Phase != PhaseDone && r.state.Phase != PhaseInactive {
		canceled := cfg != nil && cfg.Status == fleet.WindowsZeroTouchCanceled
		// Someone signed in during Windows setup, for example an Entra user after Autopilot, has an account without zero-touch.
		user := r.sys.ConsoleUser()
		notHeld := (canceled || (received && cfg == nil)) && (r.state.Phase == PhasePreparing || r.state.Phase == PhaseSignIn) &&
			(user == "" || setupOrFleetAccount(user))
		if notHeld && !r.notHeld {
			log.Info().Bool("canceled", canceled).
				Msg("windows zero-touch: Fleet doesn't hold this host, waiting at the sign-in screen")
		}
		r.notHeld = notHeld
		r.noAccountNotice = now.Before(r.noAccountNoticeUntil)
		if r.breakOutRequested() && !r.endUserSignedIn() {
			if !r.nobodyCanSignIn() {
				log.Info().Msg("windows zero-touch: Ctrl+Shift+X pressed, taking the sign-in screen gate down")
				return false, r.breakOut()
			}
			r.refuseBreakOut(now)
		}
		switch {
		case cfg != nil && (cfg.Status == fleet.WindowsZeroTouchAwaitingSignIn || canceled) && r.heldAgain():
			// Fleet sends canceled only to a host it holds, so this is a hold again, while nobody can sign in. The sign-in step
			// waits for it to come back.
			if err := r.signInAgain(); err != nil {
				return false, err
			}
			if canceled {
				cfg = nil
			}
		case notHeld:
			// Fleet doesn't hold the host (for example one it knows from an earlier install, maybe with that install's status),
			// or holds it while nobody can sign in (Windows MDM turned off, or Premium ended). The setup account is already
			// retired, so taking the gate down would leave no account to sign in with. The sign-in comes back once Fleet holds
			// the host and Windows MDM and Premium are on: for a host it never held, after IT deletes it.
			cfg = nil
		case canceled:
			// Someone has an account already: signed in during Windows setup, or the end user's from the password step.
			log.Info().Msg("windows zero-touch: canceled in Fleet")
			return false, r.endEarly()
		case received && cfg == nil:
			// After the IdP sign-in: the host was deleted in Fleet, so setup can't go on.
			log.Info().Msg("windows zero-touch: Fleet doesn't set this host up at the sign-in screen")
			return false, r.endEarly()
		}
	}
	r.enrollAsSetupAccount(now)
	// From the sign-in screen on. Ending setup early doesn't turn MDM off, so a host that broke out is moved too. While the sign-in
	// page waits for the WebView2 runtime, and once a reset's kept accounts were seen, only an enrollment the setup account made: a
	// kept account's stays as it is.
	switch {
	case r.state.Phase == PhaseInactive, r.state.Phase == PhasePreparing && !r.sys.SignInScreenUp():
	case r.state.KeptUser:
		// prepare moves it before zero-touch stops.
		if r.state.Phase != PhasePreparing && r.mdmEnrollment == nil {
			r.moveSetupAccountEnrollment(now)
		}
	case r.state.Phase == PhasePreparing && !r.setupAccountEnrolled():
	default:
		r.bindMDMEnrollment(cfg, received, now)
	}

	// The sign-in page's wait for the update check counts from Fleet's first answer, also during Windows setup.
	if cfg != nil && r.updateGateStarted.IsZero() {
		r.updateGateStarted = now
		if r.update == updateChecking {
			log.Info().Stringer("limit", updateGateLimit).Msg("windows zero-touch: the sign-in page waits for fleetd's update check")
		}
	}
	r.updateBeforeSignIn(now)
	if r.update == updateRestarting {
		// fleetd is about to restart on its new version, which goes on from here.
		return false, nil
	}

	switch r.state.Phase {
	case PhasePreparing:
		return false, r.prepare(cfg, now)
	case PhaseSignIn:
		return false, r.signIn(cfg, now)
	case PhaseSetup:
		return false, r.setup(now)
	case PhaseSetupFailed:
		// The end user is told to contact IT. It stays until someone presses Ctrl+Shift+X, or IT deletes the host in Fleet and
		// Fleet holds it again, which the checks above handle.
		r.reportSetupFailed(now)
		// On every step: the notice of a refused Ctrl+Shift+X (due to lack of accounts that can sign in) takes the status's place for a while.
		if err := r.writeSignInState(SignInState{Phase: PhaseSetupFailed, Status: statusSetupFailed}); err != nil {
			return false, errors.Join(err, r.keepBroker())
		}
		return false, r.keepBroker()
	case PhaseReady:
		return false, r.ready()
	case PhaseDone:
		return r.finish(cfg, received)
	case PhaseInactive:
		r.moveEnrollmentAgain()
		return r.cleanUp()
	default:
		// A phase this fleetd doesn't know, saved by a newer one before a downgrade: it can't resume setup, and leaving
		// the sign-in screen components in place would lock everyone out.
		log.Error().Str("phase", string(r.state.Phase)).Msg("windows zero-touch: unknown phase, taking the sign-in screen gate down")
		return false, r.endEarly()
	}
}

func (r *Runner) prepare(cfg *fleet.OrbitWindowsZeroTouch, now time.Time) error {
	// Again here after a reset, in case the kept accounts' profiles show up only after fleetd's first start: before the gate goes
	// up. Not a live check for fleetd's answer file: this start writes it while prepare is still retried.
	if r.state.AfterReset {
		kept := r.state.KeptUser
		if !kept {
			var err error
			if kept, err = r.sys.KeptUser(); err != nil {
				log.Error().Err(err).Msg("windows zero-touch: check for kept accounts")
			}
		}
		if kept {
			if !r.state.KeptUser {
				r.state.KeptUser = true
				if err := r.writeState(r.state); err != nil {
					return err
				}
			}
			// The setup account is deleted once zero-touch stops, so an MDM enrollment it made is moved to SYSTEM first, and
			// Fleet told: nothing reports it once zero-touch stopped.
			if r.mdmEnrollment != nil || !r.moveSetupAccountEnrollment(now) {
				// A start before the kept accounts showed up may have put the gate up: Ctrl+Shift+X keeps working meanwhile.
				// Without a gate, ending early would move a kept account's enrollment.
				if r.gateMayBeUp() {
					return r.keepBroker()
				}
				return nil
			}
			log.Info().Msg("windows zero-touch: a reset kept this device's accounts, so zero-touch doesn't run")
			st := r.state
			st.Phase, st.KeptUser = PhaseInactive, true
			if err := r.writeState(st); err != nil {
				return err
			}
			r.state = st
			// As after ending early: fleetd's regular setup experience only starts at fleetd's start.
			if r.restart != nil {
				r.restart("windows zero-touch doesn't run on a device whose reset kept its accounts")
			}
			return nil
		}
	}
	// Without a usable runtime the gate still goes up (password fields hidden, Ctrl+Shift+X working), but no view starts until
	// fleetd installed one. No time limit: Ctrl+Shift+X ends the wait once an account can sign in. Before the steps that can
	// keep failing.
	usable := r.webViewUsable()
	if !usable && signInDone(cfg) {
		// Back here after a restart at the sign-in page, which the end user had signed in at: that step goes on without the page.
		return r.setPhase(PhaseSignIn)
	}
	if !usable {
		r.installWebView(now)
	}
	componentsDir, err := r.componentsDir()
	if err != nil {
		return fmt.Errorf("sign-in screen components not available yet: %w", err)
	}
	// Before the gate goes up: if the view account can't be prepared, the sign-in page could never show.
	if !r.viewAccountReady {
		if err := r.sys.PrepareViewAccount(); err != nil {
			err = fmt.Errorf("prepare view account: %w", err)
			// A gate put up before a restart during the wait stays up: Ctrl+Shift+X keeps working meanwhile, as in signIn.
			if r.gateMayBeUp() {
				return errors.Join(err, r.keepBroker())
			}
			return err
		}
		r.viewAccountReady = true
	}
	// Until the sign-in state says otherwise, the credential provider keeps the password fields hidden.
	if err := r.writeSignInState(SignInState{Phase: PhasePreparing}); err != nil {
		return err
	}
	// Once per run, before a view starts: installing resets the view directory's access, which a running view needs.
	var installErr error
	if !r.providerInstalled {
		if installErr = r.sys.InstallCredentialProvider(componentsDir, r.dir); installErr == nil {
			r.providerInstalled = true
		}
	}
	// Ctrl+Shift+X must work whenever the gate may be up, also if installing it failed halfway or preparing never finishes.
	// Not while the prewarm runs: it holds the broker lock, and only one of them can hold the hotkey.
	if r.sys.SignInScreenUp() && (r.prewarm == nil || r.prewarm.Exited()) {
		if err := r.keepBroker(); err != nil {
			log.Error().Err(err).Msg("windows zero-touch: start the sign-in broker")
		}
	}
	if installErr != nil {
		return fmt.Errorf("install credential provider: %w", installErr)
	}
	if usable && !r.prewarmed {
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
	if !r.signInScreenChecked {
		// LogonUI loads credential providers only when it starts. When fleetd is installed after Windows setup, as after a reset
		// or when Windows applies a provisioning package again, LogonUI was already up and would offer Windows' own sign-in.
		check, err := r.sys.ReloadSignInScreen()
		if err != nil {
			log.Error().Err(err).Msg("windows zero-touch: check the sign-in screen loaded the credential provider")
		}
		switch {
		case err != nil || check == SignInScreenStarting:
			// Bounded, so a check that keeps failing or can't tell doesn't keep the end user from signing in.
			if r.signInScreenCheckWaits++; r.signInScreenCheckWaits < signInScreenCheckMaxWaits {
				return nil
			}
			r.signInScreenChecked = true
		case check == SignInScreenReloaded:
			log.Info().Msg("windows zero-touch: restarted the sign-in screen so it loads the credential provider")
			r.signInScreenChecked = true
			// The next steps wait for the new LogonUI, so the view comes up after it, as on a normal setup.
			return nil
		default:
			r.signInScreenChecked = true
		}
	}
	if !usable {
		return nil
	}
	if r.prewarm != nil && !r.prewarm.Exited() {
		// The prewarm's browser holds the view's profile until it exits.
		return nil
	}
	return r.setPhase(PhaseSignIn)
}

// updateBeforeSignIn checks for fleetd's update until one check gets through, and restarts fleetd on an update. It runs from
// fleetd's start, so the update usually lands during Windows setup. The check runs on its own goroutine: a download takes
// minutes, and the steps must go on.
func (r *Runner) updateBeforeSignIn(now time.Time) {
	if r.updateCheck != nil {
		select {
		case res := <-r.updateCheck:
			if res.updated && r.mdmEnrollmentHoldsUpdates(now) {
				// A restart would cut the setup account's MDM enrollment off: the update waits for it, and so does the sign-in page.
				r.updateCheck <- res
				return
			}
			r.updateCheck = nil
			switch {
			case res.updated && r.updatesHeldNow(now):
				// The sign-in page stopped waiting. The new version starts with fleetd's next start.
				log.Info().Msg("windows zero-touch: fleetd updated after the sign-in page showed, not restarting during setup")
				r.update = updateSettled
				if r.restartAfterHold != nil {
					r.restartAfterHold()
				}
			case res.updated:
				log.Info().Msg("windows zero-touch: fleetd updated before the sign-in page, restarting")
				r.update = updateRestarting
				r.restart("windows zero-touch: updated before the sign-in page")
			case errors.As(res.err, new(*retry.ExcessRetriesError)):
				// fleetd skips a target for a day after its download failed three times, so no retry can get it in time.
				log.Warn().Err(res.err).Msg("windows zero-touch: fleetd's update can't be downloaded for now, setting up with " +
					"this version")
				r.update = updateSettled
			case res.err != nil:
				log.Debug().Err(res.err).Msg("windows zero-touch: update check before the sign-in page")
				r.updateCheckNext = now.Add(updateCheckInterval)
			default:
				log.Info().Msg("windows zero-touch: fleetd is up to date")
				r.update = updateSettled
			}
		default:
		}
		return
	}
	if r.update != updateChecking || (r.state.Phase != PhasePreparing && r.state.Phase != PhaseSignIn) || now.Before(r.updateCheckNext) {
		return
	}
	results := make(chan updateCheckResult, 1)
	r.updateCheck = results
	go func() {
		updated, err := r.checkForUpdates()
		results <- updateCheckResult{updated: updated, err: err}
	}()
}

// waitsForUpdate reports whether the sign-in page waits for fleetd's update check, for updateGateLimit at most.
func (r *Runner) waitsForUpdate(now time.Time) bool {
	if r.update != updateChecking {
		return r.update == updateRestarting
	}
	if now.Sub(r.updateGateStarted) < updateGateLimit {
		return true
	}
	log.Warn().Msg("windows zero-touch: fleetd's update check didn't finish in time, setting up with this version")
	r.update = updateSettled
	return false
}

// saveSignInPageShown keeps the saved copy of signInPageShown current, for a fleetd that restarts at the sign-in page. A failed
// save is retried on the next step.
func (r *Runner) saveSignInPageShown() {
	shown := r.signInPageShown && r.state.Phase == PhaseSignIn
	if r.state.SignInPageShown == shown {
		return
	}
	st := r.state
	st.SignInPageShown = shown
	if err := r.writeState(st); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: save whether the sign-in page is shown")
		return
	}
	r.state = st
}

// updatesHeldNow also covers the setup account's MDM enrollment: fleetd's restart would cut it off.
func (r *Runner) updatesHeldNow(now time.Time) bool {
	return (r.state.Phase == PhaseSignIn && r.signInPageShown) || r.state.Phase == PhaseSetup || r.state.Phase == PhaseReady ||
		r.mdmEnrollmentHoldsUpdates(now)
}

// mdmEnrollmentHoldsUpdates is false past the enrollment's time limit: an update may be the only fix for one that can't be stopped.
func (r *Runner) mdmEnrollmentHoldsUpdates(now time.Time) bool {
	return r.mdmEnrollment != nil && now.Sub(r.mdmEnrollmentStarted) <= mdmEnrollTimeLimit
}

// wantsUpdatesHeld reports whether fleetd's updates wait for setup, see HoldsUpdates.
func (r *Runner) wantsUpdatesHeld(now time.Time) bool {
	if !r.updatesHeldNow(now) {
		return false
	}
	if r.updateHoldUntil.IsZero() {
		r.updateHoldUntil = now.Add(updateHoldLimit)
		r.updateHoldDeadline.Store(r.updateHoldUntil.UnixNano())
	}
	return now.Before(r.updateHoldUntil)
}

func (r *Runner) signIn(cfg *fleet.OrbitWindowsZeroTouch, now time.Time) error {
	// prepare() checked it, but a restart while the end user had the sign-in page resumes here. Once Fleet says the end user signed
	// in, the page isn't needed.
	if !signInDone(cfg) && !r.webViewUsable() {
		// Here, not only in prepare, which may keep failing before it gets to them: the broker stops the view once the file says
		// so, and Ctrl+Shift+X must keep working while the gate stays up.
		if err := r.writeSignInState(SignInState{Phase: PhasePreparing}); err != nil {
			return err
		}
		if r.prewarm == nil || r.prewarm.Exited() {
			if err := r.keepBroker(); err != nil {
				log.Error().Err(err).Msg("windows zero-touch: start the sign-in broker")
			}
		}
		return r.setPhase(PhasePreparing)
	}
	switch {
	case cfg == nil || cfg.Status == fleet.WindowsZeroTouchAwaitingSignIn:
		view := ViewConfig{AllowedOrigins: r.allowedOrigins(cfg), Waiting: cfg == nil && r.notHeld}
		status := statusWaiting
		// Not before the hold is saved: after a restart, this install's own sign-in would look like an earlier install's.
		switch {
		case cfg == nil || r.heldUnsaved:
		case r.waitsForUpdate(now):
			view.Updating, status = true, statusUpdating
		default:
			view.URL, view.LatestURL, status = cfg.SignInURL, cfg.SignInURL, statusSignIn
			// The view loads any new URL, and the end user may be signing in at the IdP: a link that differs only in its error
			// keeps the page the view has. Sign in checks again.
			if current, err := r.readViewConfig(); err == nil && sameSignInPage(current.URL, view.URL) {
				view.URL = current.URL
			}
		}
		// The hold goes up before the view gets the page: a periodic update that finishes in between mustn't restart fleetd.
		pageShown := r.signInPageShown
		if view.URL != "" {
			r.signInPageShown = true
			r.holdsUpdates.Store(r.wantsUpdatesHeld(now))
			// Saved first too: a fleetd that stops right after the view has the page must still hold updates at its next start.
			r.saveSignInPageShown()
		}
		if err := r.writeViewConfig(view); err != nil {
			r.signInPageShown = pageShown
			return errors.Join(err, r.keepBrokerWithoutViewConfig())
		}
		// A view keeps its page while it gets no other: after a restart at the sign-in page, until Fleet answers.
		if view.Waiting || view.Updating {
			r.signInPageShown = false
		}
		if err := r.writeSignInState(SignInState{Phase: PhaseSignIn, Status: status}); err != nil {
			return errors.Join(err, r.keepBroker())
		}
		return r.keepBroker()
	case cfg.Status == fleet.WindowsZeroTouchCompleted || cfg.Status == fleet.WindowsZeroTouchFailed:
		// Only fleetd reports these, from later phases, so its saved state is behind Fleet's and setup can't resume. Keeping the
		// gate would lock everyone out.
		log.Error().Str("status", string(cfg.Status)).
			Msg("windows zero-touch: Fleet says setup already ended, taking the sign-in screen gate down")
		return r.endEarly()
	case cfg.Status == fleet.WindowsZeroTouchSettingUp && cfg.EndUser != nil && cfg.EndUser.IdPUsername != "":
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
	// Setting up without the end user's IdP account yet (Fleet links it at the sign-in), or a status this fleetd doesn't know:
	// wait for Fleet, with Ctrl+Shift+X still working.
	if !r.waitingForFleetLogged {
		log.Info().Str("status", string(cfg.Status)).Msg("windows zero-touch: waiting for Fleet to tell who signed in")
		r.waitingForFleetLogged = true
	}
	// On every step, like the other steps: the notice of a refused Ctrl+Shift+X takes the status's place for a while.
	if err := r.writeSignInState(SignInState{Phase: PhaseSignIn, Status: statusWaiting}); err != nil {
		return errors.Join(err, r.keepBroker())
	}
	return r.keepBroker()
}

func (r *Runner) setup(now time.Time) error {
	if r.disableSetupExperience {
		// Also after a stop between the two saves: there's nothing to wait for in Fleet.
		if !r.state.SetupStarted {
			log.Info().Msg("windows zero-touch: the setup experience is turned off in this package, going to the password step")
			if err := setupexperience.WriteSetupExperienceStatusFile(r.rootDir, &setupexperience.SetupExperienceInfo{
				TimeInitiated: now, TimeFinished: &now,
			}); err != nil {
				return fmt.Errorf("write setup experience status: %w", err)
			}
			st := r.state
			st.SetupStarted = true
			if err := r.writeState(st); err != nil {
				return err
			}
			r.state = st
		}
		return r.setPhase(PhaseReady)
	}
	if !r.state.SetupStarted {
		// Started once per run: starting it again makes Fleet queue every step again, so a failed local write below only
		// retries the write.
		if r.setupInit == nil {
			res, err := r.client.InitiateSetupExperience()
			if err != nil {
				// Tried again on the next step. The tile and the broker stay meanwhile, for Ctrl+Shift+X and its notice.
				return errors.Join(fmt.Errorf("start setup experience: %w", err), r.showSetup())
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
		st := r.state
		st.SetupStarted, st.SetupEnabled = true, r.setupInit.Enabled
		if err := r.writeState(st); err != nil {
			return err
		}
		r.state = st
		r.setupClock, r.setupClockBase = r.setupInitAt, 0
	}
	if err := r.showSetup(); err != nil {
		return err
	}

	if now.Sub(r.lastStatusCheck) < statusCheckInterval {
		return nil
	}
	r.lastStatusCheck = now
	elapsed := r.setupElapsed(now)
	if elapsed-r.state.SetupElapsed >= setupElapsedSaveInterval {
		r.state.SetupElapsed = elapsed
		if err := r.writeState(r.state); err != nil {
			log.Error().Err(err).Msg("windows zero-touch: save state")
		}
	}
	status, err := r.client.GetSetupExperienceStatus(false)
	if err != nil {
		return fmt.Errorf("get setup experience status: %w", err)
	}
	result := SetupResult(status, elapsed)
	if result == setupFinished && r.state.SetupEnabled && !SetupHasSteps(status) && elapsed < setupItemsWait {
		// Fleet queued steps, so an empty status this soon is a stale read: the gate stays until the steps show up.
		return nil
	}
	switch result {
	case setupRunning:
		return nil
	case setupFailed:
		log.Info().Msg("windows zero-touch: a required setup step failed, or setup ran past its time limit with all software required")
		if err := r.writeSignInState(SignInState{Phase: PhaseSetupFailed, Status: statusSetupFailed}); err != nil {
			return err
		}
		return r.setPhase(PhaseSetupFailed)
	default:
		return r.setPhase(PhaseReady)
	}
}

// showSetup keeps the setup tile, the progress page and the broker.
func (r *Runner) showSetup() error {
	// The progress page is for the end user; setup goes on without it, and the password step comes when it's done.
	if err := r.writeSetupPage(); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: write setup page")
	}
	if err := r.writeSignInState(SignInState{Phase: PhaseSetup, Status: statusSetup, FullName: r.state.FullName}); err != nil {
		return errors.Join(err, r.keepBroker())
	}
	if err := r.keepBroker(); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: show setup progress")
	}
	return nil
}

func (r *Runner) writeSetupPage() error {
	pageURL, err := r.setupPageURL()
	if err != nil {
		return fmt.Errorf("setup page url: %w", err)
	}
	return r.writeViewConfig(ViewConfig{URL: pageURL, AllowedOrigins: r.allowedOrigins(nil)})
}

// keepAwake keeps the computer from going to sleep while setup runs, which would pause its installs.
func (r *Runner) keepAwake() {
	switch inSetup := r.state.Phase == PhaseSetup; {
	case inSetup && r.stopKeepAwake == nil:
		r.stopKeepAwake = r.sys.KeepAwake(keepAwakeLimit)
	case !inSetup && r.stopKeepAwake != nil:
		r.stopKeepAwake()
		r.stopKeepAwake = nil
	}
}

// setupElapsed is how long setup has run, across restarts. The time fleetd wasn't running isn't counted.
func (r *Runner) setupElapsed(now time.Time) time.Duration {
	if r.setupClock.IsZero() {
		r.setupClock, r.setupClockBase = now, r.state.SetupElapsed
	}
	return r.setupClockBase + now.Sub(r.setupClock)
}

func (r *Runner) ready() error {
	// The view closes, and the broker lifts the lock screen so the end user lands on the password fields. The broker
	// only lifts it once it reads the ready phase after the view closed, so the phase goes first.
	if err := r.writeSignInState(SignInState{
		Phase: PhaseReady, FullName: r.state.FullName, Username: r.state.Username,
	}); err != nil {
		return err
	}
	// The broker stops the view on the ready phase anyway, so a failed write mustn't keep the sign-in from being noticed.
	if err := r.writeViewConfig(ViewConfig{Close: true}); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: close the sign-in view")
	}
	// The broker stays through the password step, for Ctrl+Shift+X.
	if err := r.keepBroker(); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: keep the sign-in broker for the password step")
	}
	if !r.endUserSignedIn() {
		return nil
	}
	log.Info().Msg("windows zero-touch: end user signed in to Windows")
	return r.setPhase(PhaseDone)
}

// heldAgain reports whether Fleet's hold is newer than the end user's IdP sign-in: IT deleted the host, and fleetd enrolled
// as a new one. Fleet has no end user for it, and keeps its work from starting until someone signs in.
func (r *Runner) heldAgain() bool {
	switch r.state.Phase {
	case PhaseSetup, PhaseSetupFailed:
		return true
	case PhaseReady:
		// Not once the password step created the account: the end user is signing in to Windows.
		return !r.accountCreated() && !r.endUserSignedIn()
	}
	return false
}

// wantsHold reports whether Fleet holding this install would still lead to an IdP sign-in.
func (r *Runner) wantsHold() bool {
	if r.state.Phase == PhasePreparing || r.state.Phase == PhaseSignIn {
		return true
	}
	return r.heldAgain()
}

// accountCreated reports whether the credential provider created the end user's account at the password step. It records the
// account only after creating it, and the name fleetd chose was free, so a taken name counts too.
func (r *Runner) accountCreated() bool {
	if _, err := os.Stat(filepath.Join(r.dir, AccountFile)); !errors.Is(err, os.ErrNotExist) {
		return true
	}
	taken, err := r.sys.NameTaken(r.state.Username)
	return taken || err != nil
}

// signInAgain goes back to the IdP sign-in, forgetting the end user and the setup of the host IT deleted.
func (r *Runner) signInAgain() error {
	if r.state.Phase == PhaseReady {
		// The credential provider checks for the ready phase before it creates the account, so the password step closes first.
		// An account created before that stays, and ready() opens the step again.
		if err := r.writeSignInState(SignInState{Phase: PhaseSignIn, Status: statusWaiting}); err != nil {
			return err
		}
		if r.accountCreated() {
			log.Info().Msg("windows zero-touch: Fleet holds this host again, but the end user's account was just created")
			return nil
		}
	}
	st := r.state
	st.Phase = PhaseSignIn
	st.Username, st.FullName = "", ""
	st.SetupStarted, st.SetupEnabled, st.SetupElapsed, st.FailedReported = false, false, 0, false
	if err := r.writeState(st); err != nil {
		return err
	}
	log.Info().Str("from", string(r.state.Phase)).Msg("windows zero-touch: Fleet holds this host again, back to the IdP sign-in")
	r.state = st
	r.setupInit, r.setupClock, r.lastStatusCheck, r.waitingForFleetLogged = nil, time.Time{}, time.Time{}, false
	r.failedReportDelay, r.failedReportNextAttempt = 0, time.Time{}
	return nil
}

// endUserSignedIn reports whether the end user chose a password at the password step and signed in.
func (r *Runner) endUserSignedIn() bool {
	if r.state.Phase != PhaseReady {
		return false
	}
	user := r.sys.ConsoleUser()
	return user != "" && sameAccount(user, r.state.Username)
}

// endEarly takes the gate down when setup can't go on: Fleet canceled it or doesn't hold the host, or the sign-in screen
// can't work on this device.
func (r *Runner) endEarly() error {
	st := r.state
	st.EndedEarly = true
	// Once only: the saved phase keeps this from running again. fleetd's regular setup experience only starts at fleetd's
	// start, once zero-touch is over.
	return r.takeGateDown(st, !st.SetupStarted)
}

// nobodyCanSignIn reports whether taking the gate down would leave a device that nobody can sign in to: the setup account is
// retired, and the managed local admin exists only once Fleet created it over MDM. A check that fails doesn't count, so that
// Ctrl+Shift+X keeps working.
func (r *Runner) nobodyCanSignIn() bool {
	exists, err := r.sys.SignInAccountExists()
	if err != nil {
		log.Error().Err(err).Msg("windows zero-touch: check for an account to sign in with")
		return false
	}
	return !exists
}

// refuseBreakOut keeps the gate up after Ctrl+Shift+X, and has the tile say why for a while. The broker exited on the key press,
// which closed the view over the tile; it starts again after the notice.
func (r *Runner) refuseBreakOut(now time.Time) {
	r.noAccountNoticeUntil, r.noAccountNotice = now.Add(noAccountNoticeTime), true
	// No broker starts while the file is there, so the next step tries again.
	if err := os.Remove(filepath.Join(r.dir, BreakOutFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Error().Err(err).Msg("windows zero-touch: remove the break-out file")
		return
	}
	log.Info().Msg("windows zero-touch: Ctrl+Shift+X pressed, but this device has no account to sign in with, keeping the sign-in " +
		"screen gate")
	r.brokerBrokeOut = r.broker != nil
}

// breakOut takes the gate down for good after Ctrl+Shift+X. Fleet isn't told, and the host stays as it is there. Windows
// offers its other sign-in options again after a restart, which the tile asks for.
func (r *Runner) breakOut() error {
	st := r.state
	st.BrokeOut = true
	return r.takeGateDown(st, false)
}

// takeGateDown moves to the done phase with st, the state that says why, once that's saved.
func (r *Runner) takeGateDown(st State, restart bool) error {
	// Best effort: finish stops the broker, and the gate must come down even if the view can't be told to close.
	if err := r.writeViewConfig(ViewConfig{Close: true}); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: close the sign-in view")
	}
	// With the done phase the credential provider has nothing to offer, and its filter lets every other provider back.
	if err := r.writeSignInState(doneSignInState(st)); err != nil {
		return r.gateDownUnsaved(err)
	}
	from := r.state.Phase
	st.Phase = PhaseDone
	if err := r.writeState(st); err != nil {
		return r.gateDownUnsaved(err)
	}
	log.Info().Str("from", string(from)).Str("to", string(PhaseDone)).Msg("windows zero-touch: phase")
	r.state = st
	if restart && r.restart != nil {
		r.restart("windows zero-touch ended before the setup experience started")
	}
	return nil
}

// gateDownUnsaved unregisters the credential provider when the gate can't be recorded as down, so it doesn't stay up. The
// step that failed is retried, and the cleanup runs once it's saved.
func (r *Runner) gateDownUnsaved(saveErr error) error {
	if err := r.sys.RemoveCredentialProvider(); err != nil {
		return errors.Join(saveErr, fmt.Errorf("remove credential provider: %w", err))
	}
	r.providerInstalled = false
	return saveErr
}

func doneSignInState(st State) SignInState {
	signIn := SignInState{Phase: PhaseDone}
	switch {
	case st.BrokeOut:
		signIn.Status = statusBrokeOut
	case st.EndedEarly:
		signIn.Status = statusEndedEarly
	}
	return signIn
}

// finish removes the sign-in screen components and tells Fleet. It's done once the setup account is gone too, and the MDM
// enrollment is on SYSTEM if Fleet set the host up with zero-touch.
func (r *Runner) finish(cfg *fleet.OrbitWindowsZeroTouch, received bool) (bool, error) {
	if !r.cleanedUp {
		if err := r.removeComponents(); err != nil {
			return false, err
		}
		r.cleanedUp = true
	}
	// The device is cleaned up while Fleet can't be reached; only finishing waits for the report.
	var reportErr error
	if !r.state.CompletedReported && !r.state.ended() {
		if err := r.client.ReportWindowsZeroTouchResult(fleet.WindowsZeroTouchCompleted); err != nil {
			reportErr = fmt.Errorf("report completion: %w", err)
		} else {
			r.state.CompletedReported = true
			if err := r.writeState(r.state); err != nil {
				return false, err
			}
		}
	}
	// After the report: a file that stays locked (a view process that hasn't exited) mustn't keep Fleet waiting.
	if !r.leftoversRemoved {
		if err := r.removeLeftovers(); err != nil {
			return false, errors.Join(reportErr, err)
		}
		r.leftoversRemoved = true
	}
	if !r.setupAccountGone() {
		return false, reportErr
	}
	// Only now, since the setup account is deleted once Windows setup ended: Shift+F10 stays off during Windows setup, also
	// when zero-touch ended early.
	if !r.shiftF10Allowed {
		if err := r.sys.AllowShiftF10(); err != nil {
			return false, errors.Join(reportErr, fmt.Errorf("allow shift+f10: %w", err))
		}
		r.shiftF10Allowed = true
	}
	if reportErr != nil {
		return false, reportErr
	}
	// Fleet refuses SYSTEM from a host it doesn't set up with zero-touch. A device whose setup ended early may not have an MDM
	// enrollment until someone signs in and fleetd enrolls it. A newer enrollment than the reported one waits for its report, so
	// after a restart this run must have looked first.
	reported := r.state.BoundEnrollmentID != "" && r.enrollmentChecked &&
		(r.seenEnrollmentID == "" || r.seenEnrollmentID == r.state.BoundEnrollmentID)
	// After a reset that kept accounts, a kept account's enrollment isn't moved, so there's nothing to wait for.
	if !reported && r.state.KeptUser {
		reported = !r.setupAccountEnrolled()
	}
	if !reported && (!received || cfg != nil) {
		return false, nil
	}
	r.state.Finished = true
	if err := r.writeState(r.state); err != nil {
		return false, err
	}
	return true, nil
}

func (r *Runner) removeComponents() error {
	var errs []error
	// The broker closes the view and gives back what it borrowed (desktop access, the view account's profile) when it sees
	// this; it's only stopped if it doesn't.
	if err := r.writeSignInState(doneSignInState(r.state)); err != nil {
		errs = append(errs, err)
	}
	// Both hold the view account's profile, which is deleted with the leftovers.
	for _, p := range []Process{r.broker, r.prewarm} {
		if p == nil {
			continue
		}
		for deadline := time.Now().Add(brokerExitWait); !p.Exited() && time.Now().Before(deadline); {
			time.Sleep(250 * time.Millisecond)
		}
		if !p.Exited() {
			if err := p.Stop(); err != nil {
				return fmt.Errorf("stop sign-in view: %w", err)
			}
		}
	}
	// Nothing needs the runtime now. Edge Update finishes an install it already started. One that doesn't stop holds up nothing
	// here: a later fleetd start removes its folder.
	if r.webViewInstall != nil && !r.webViewInstall.Exited() {
		if err := r.webViewInstall.Stop(); err != nil {
			log.Error().Err(err).Msg("windows zero-touch: stop the WebView2 install")
		}
	}
	if err := r.sys.RemoveCredentialProvider(); err != nil {
		errs = append(errs, fmt.Errorf("remove credential provider: %w", err))
	} else {
		r.providerInstalled = false
	}
	if err := os.Remove(filepath.Join(r.dir, BreakOutFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, fmt.Errorf("remove break-out file: %w", err))
	}
	return errors.Join(errs...)
}

// moveEnrollmentAgain moves the MDM enrollment to SYSTEM on a device whose setup had finished, if zero-touch moved one before and this
// one belongs to the setup account that's back: the power loss can undo that move too. Any other enrollment stays as it is. Errors are
// logged and retried.
func (r *Runner) moveEnrollmentAgain() {
	r.checkSetupAccount()
	if r.state.SetupAccountDeleted || r.movedEnrollment() == "" {
		return
	}
	_, asSetupAccount, err := r.sys.FleetMDMEnrollment()
	if err == nil && asSetupAccount {
		_, err = r.sys.BindMDMEnrollmentToSystem()
	}
	if err != nil {
		log.Error().Err(err).Msg("windows zero-touch: move mdm enrollment to system again")
	}
}

// cleanUp removes what an earlier step may have put in place, and waits for the setup account to be retired, without telling Fleet:
// on a device whose reset kept its accounts, or whose setup had finished before this run.
func (r *Runner) cleanUp() (bool, error) {
	// As Decide does for a device that doesn't run zero-touch.
	if !r.shiftF10Allowed {
		if err := r.sys.AllowShiftF10(); err != nil {
			return false, fmt.Errorf("allow shift+f10: %w", err)
		}
		r.shiftF10Allowed = true
	}
	if !r.cleanedUp {
		if err := r.removeComponents(); err != nil {
			return false, err
		}
		r.cleanedUp = true
	}
	if !r.leftoversRemoved {
		if err := r.removeLeftovers(); err != nil {
			return false, err
		}
		r.leftoversRemoved = true
	}
	if !r.setupAccountGone() {
		return false, nil
	}
	r.state.Finished = true
	if err := r.writeState(r.state); err != nil {
		return false, err
	}
	return true, nil
}

// removeLeftovers deletes what the sign-in screen no longer needs. sign-in.json stays: a LogonUI that still has the credential
// provider loaded reads it until the next restart. The view account goes here: Windows can keep its profile busy a while.
func (r *Runner) removeLeftovers() error {
	var errs []error
	if err := r.sys.DeleteViewAccount(); err != nil {
		errs = append(errs, fmt.Errorf("delete view account: %w", err))
	}
	if err := os.RemoveAll(filepath.Join(r.dir, ViewDir)); err != nil {
		errs = append(errs, fmt.Errorf("remove view directory: %w", err))
	}
	if err := os.Remove(filepath.Join(r.dir, AccountFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, fmt.Errorf("remove %s: %w", AccountFile, err))
	}
	// Also what a restart or a stopped download left there. A bootstrapper started before a restart keeps it until it exits,
	// and mustn't hold up the end of setup: a later fleetd start removes it.
	removeWebViewDir(r.dir)
	if r.removeDownloadedComponents != nil {
		if err := r.removeDownloadedComponents(); err != nil {
			errs = append(errs, fmt.Errorf("remove downloaded sign-in screen components: %w", err))
		}
	}
	return errors.Join(errs...)
}

func removeWebViewDir(dir string) {
	if err := os.RemoveAll(filepath.Join(dir, webViewDir)); err != nil {
		log.Warn().Err(err).Msg("windows zero-touch: remove the WebView2 bootstrapper directory, a later fleetd start tries again")
	}
}

// keepBrokerWithoutViewConfig keeps Ctrl+Shift+X working when the view's configuration can't be written. Without one the view
// shows the waiting page, while a file left from before could show a sign-in link this step withholds: the broker only starts
// once it's gone.
func (r *Runner) keepBrokerWithoutViewConfig() error {
	if err := os.Remove(filepath.Join(r.dir, ViewDir, ViewConfigFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove the view configuration: %w", err)
	}
	return r.keepBroker()
}

func (r *Runner) breakOutRequested() bool {
	_, err := os.Stat(filepath.Join(r.dir, BreakOutFile))
	return err == nil
}

// retireSetupAccount makes the password of the account from unattend.xml useless during Windows setup, and deletes the
// account once Windows setup ended. Errors are logged: it's retried on every step until it works.
func (r *Runner) retireSetupAccount() {
	r.checkSetupAccount()
	if r.state.SetupAccountDeleted {
		return
	}
	inSetup, err := r.sys.SetupInProgress()
	if err != nil {
		log.Error().Err(err).Msg("windows zero-touch: check windows setup")
		return
	}
	if inSetup || r.keepsSetupAccount() {
		if r.setupAccountPasswordChanged {
			return
		}
		changed, err := r.sys.ChangeSetupAccountPassword()
		if err != nil {
			log.Error().Err(err).Msg("windows zero-touch: change the setup account's password")
			return
		}
		if changed {
			log.Info().Msg("windows zero-touch: changed the setup account's password")
			r.setupAccountPasswordChanged = true
		}
		return
	}
	// Once Windows setup ended and MDM enrollment doesn't need it, also when someone is signed in already.
	if err := r.sys.DeleteSetupAccount(); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: delete the setup account")
		return
	}
	r.state.SetupAccountDeleted, r.setupAccountChecked = true, true
	if err := r.writeState(r.state); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: save state")
	}
}

// checkSetupAccount looks once per fleetd start whether a setup account saved as deleted is there again (see accountsBack), so it's
// retired like the first time. Errors are logged and retried.
func (r *Runner) checkSetupAccount() {
	if r.setupAccountChecked || !r.state.SetupAccountDeleted {
		return
	}
	back, err := r.sys.SetupAccountExists()
	if err != nil {
		log.Error().Err(err).Msg("windows zero-touch: check for the setup account")
		return
	}
	r.setupAccountChecked = true
	if back {
		log.Info().Msg("windows zero-touch: the setup account saved as deleted is there again")
		r.state.SetupAccountDeleted = false
	}
}

// setupAccountGone reports whether the setup account is deleted and this run made sure of it.
func (r *Runner) setupAccountGone() bool {
	return r.state.SetupAccountDeleted && r.setupAccountChecked
}

// keepsSetupAccount reports whether the setup account outlives Windows setup for now. Until someone signs in, Windows only enrolls
// in MDM from a process that runs as a user's account, and this is the only one fleetd can log on.
func (r *Runner) keepsSetupAccount() bool {
	if r.mdmEnrollment != nil || r.mdmAttemptPending {
		return true
	}
	// A finished setup, or a reset that kept the accounts, that never moved an enrollment has none to move now (see
	// moveEnrollmentAgain).
	if (r.state.Finished || r.state.Phase == PhaseInactive) && r.movedEnrollment() == "" {
		return false
	}
	enrolled, asSetupAccount, err := r.sys.FleetMDMEnrollment()
	if err != nil {
		log.Error().Err(err).Msg("windows zero-touch: check the mdm enrollment's account")
		return true
	}
	// Deleting the account an enrollment belongs to can unenroll the device, so it stays until that enrollment moved.
	if r.state.Finished || r.state.Phase == PhaseInactive {
		return asSetupAccount
	}
	if r.state.Phase == PhaseDone {
		// After a reset that kept the device's accounts, the move runs whether Fleet holds the host or not.
		if r.state.KeptUser {
			return asSetupAccount
		}
		// Zero-touch ended, so only while that move is still to come: on a host that Fleet sets up with zero-touch.
		cfg, received := r.currentConfig()
		return asSetupAccount && r.state.FleetHeld && (cfg != nil || !received)
	}
	return !enrolled || asSetupAccount
}

// canEnrollAsSetupAccount reports whether an MDM enrollment that Windows refused can run as the setup account: from the sign-in
// screen until zero-touch ends, while the account is there. Only on a host that Fleet holds, as for bindMDMEnrollment, which
// moves that enrollment to SYSTEM.
func (r *Runner) canEnrollAsSetupAccount() bool {
	switch r.state.Phase {
	case PhasePreparing:
		// Also while the sign-in page waits for the WebView2 runtime: the enrollment doesn't need it.
		if !r.sys.SignInScreenUp() {
			return false
		}
	case PhaseSignIn, PhaseSetup, PhaseSetupFailed, PhaseReady:
	default:
		return false
	}
	return r.state.FleetHeld && !r.notHeld && !r.state.SetupAccountDeleted
}

// resolveInterruptedMDMEnrollAttempt resolves an MDM enrollment attempt that was cut off: the device lost power or fleetd was
// stopped during it, or fleetd stopped it. Windows finishes some of the enrollments such an attempt was making and leaves others
// dead, so until fleetd knows which, the setup account stays to enroll again.
func (r *Runner) resolveInterruptedMDMEnrollAttempt(now time.Time) {
	// Not while an attempt runs: its record is there too.
	if r.mdmEnrollment != nil || !r.mdmEnrollMu.TryLock() {
		return
	}
	defer r.mdmEnrollMu.Unlock()
	r.resolveInterruptedMDMEnrollAttemptLocked(now)
}

// resolveInterruptedMDMEnrollAttemptLocked is resolveInterruptedMDMEnrollAttempt for a caller that holds mdmEnrollMu.
func (r *Runner) resolveInterruptedMDMEnrollAttemptLocked(now time.Time) {
	if now.Before(r.mdmResolveNextAttempt) {
		return
	}
	delay := r.mdmResolveDelay
	pending, err := r.sys.ResolveInterruptedMDMEnrollAttempt(filepath.Join(r.dir, mdmEnrollAttemptFile))
	r.mdmResolveDelay = 0
	if err != nil {
		r.mdmResolveDelay = min(max(2*delay, mdmEnrollRetryMinDelay), mdmEnrollRetryMaxDelay)
		r.mdmResolveNextAttempt = now.Add(r.mdmResolveDelay)
		log.Error().Err(err).Stringer("retry_in", r.mdmResolveDelay).
			Msg("windows zero-touch: resolve an mdm enrollment attempt that was cut off")
	}
	switch {
	case pending && !r.mdmAttemptPending:
		log.Info().Msg("windows zero-touch: an mdm enrollment attempt was cut off, waiting to see whether Windows finished the " +
			"enrollment")
	case !pending && r.mdmAttemptPending:
		log.Info().Msg("windows zero-touch: the mdm enrollment attempt that was cut off is resolved")
	}
	r.mdmAttemptPending = pending
}

// enrollAsSetupAccount makes the MDM enrollment that Windows refused from SYSTEM, see EnrollInMDM, in a process that runs as the setup
// account. One at a time, and a failed one is tried again after a growing delay.
func (r *Runner) enrollAsSetupAccount(now time.Time) {
	r.mu.Lock()
	args := r.mdmEnrollRequest
	r.mdmEnrollRequest = nil
	r.mu.Unlock()

	if r.mdmEnrollment != nil {
		switch {
		case r.mdmEnrollment.Exited():
			r.mdmEnrollment = nil
			// An attempt that was stopped left its record, and maybe an enrollment that Windows never finished. SYSTEM's attempt
			// stays out until that's resolved: it would remove the record. An earlier failure's retry delay doesn't hold this up.
			r.mdmEnrollMu.Lock()
			r.mdmResolveNextAttempt = time.Time{}
			r.resolveInterruptedMDMEnrollAttemptLocked(now)
			r.setupAccountEnrolls.Store(false)
			r.mdmEnrollMu.Unlock()
			if enrolled, _, err := r.sys.FleetMDMEnrollment(); err != nil || !enrolled {
				r.mdmEnrollFailed(now, err, "windows zero-touch: mdm enrollment as the setup account failed")
				return
			}
			r.mdmEnrollDelay, r.mdmEnrollNextAttempt = 0, time.Time{}
			log.Info().Msg("windows zero-touch: enrolled in mdm as the setup account")
		case now.Sub(r.mdmEnrollmentStarted) > mdmEnrollTimeLimit:
			log.Error().Msg("windows zero-touch: mdm enrollment as the setup account didn't return, stopping it")
			if err := r.mdmEnrollment.Stop(); err != nil {
				log.Error().Err(err).Msg("windows zero-touch: stop mdm enrollment as the setup account")
			}
		}
		return
	}
	if args == nil || !r.canEnrollAsSetupAccount() || now.Before(r.mdmEnrollNextAttempt) {
		return
	}
	// Not while the receiver's attempt from SYSTEM runs. If Windows refuses that one too, it asks again.
	if !r.mdmEnrollMu.TryLock() {
		return
	}
	r.setupAccountEnrolls.Store(true)
	r.mdmEnrollMu.Unlock()
	p, err := r.sys.EnrollMDMAsSetupAccount(*args)
	if err != nil {
		r.setupAccountEnrolls.Store(false)
		r.mdmEnrollFailed(now, err, "windows zero-touch: start mdm enrollment as the setup account")
		return
	}
	r.mdmEnrollment, r.mdmEnrollmentStarted = p, now
	log.Info().Msg("windows zero-touch: nobody is signed in, enrolling in mdm as the setup account")
}

func (r *Runner) mdmEnrollFailed(now time.Time, err error, msg string) {
	r.mdmEnrollDelay = min(max(2*r.mdmEnrollDelay, mdmEnrollRetryMinDelay), mdmEnrollRetryMaxDelay)
	r.mdmEnrollNextAttempt = now.Add(r.mdmEnrollDelay)
	log.Error().Err(err).Dur("retry_in", r.mdmEnrollDelay).Msg(msg)
}

// gateMayBeUp reports whether an earlier start may have left the gate up with nothing listening for Ctrl+Shift+X. The sign-in
// state is written right before the gate is installed, so without it no gate went up.
func (r *Runner) gateMayBeUp() bool {
	if _, err := os.Stat(filepath.Join(r.dir, SignInStateFile)); err != nil {
		return false
	}
	return r.sys.SignInScreenUp() && (r.prewarm == nil || r.prewarm.Exited())
}

// keepBroker keeps the broker running on the sign-in desktop, starting it again if it exited. It shows the view, and
// listens for Ctrl+Shift+X.
func (r *Runner) keepBroker() error {
	if !r.sys.SignInScreenUp() && r.sys.ConsoleUser() != "" {
		return nil
	}
	if r.broker != nil && !r.broker.Exited() {
		return nil
	}
	// It exited because someone pressed Ctrl+Shift+X, which the next step handles. Checked after the exit: the broker writes
	// the file before it exits.
	if r.breakOutRequested() {
		return nil
	}
	// The view would cover the tile's notice. The password step has none.
	if r.noAccountNotice && r.state.Phase != PhaseReady {
		return nil
	}
	now := time.Now()
	switch {
	case r.broker != nil && r.brokerBrokeOut:
		// It exited for the key press, not on its own.
		r.broker, r.brokerBrokeOut, r.brokerDelay, r.brokerNextStart = nil, false, 0, time.Time{}
	case r.broker != nil:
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

// bindMDMEnrollment moves the Windows MDM enrollment to SYSTEM and tells Fleet, once per enrollment. Only on a host that
// Fleet sets up with zero-touch: Fleet refuses SYSTEM from any other host, and would keep sending user-scoped profiles to an
// enrollment that can't apply them. Errors are logged and retried.
func (r *Runner) bindMDMEnrollment(cfg *fleet.OrbitWindowsZeroTouch, received bool, now time.Time) {
	if cfg == nil && (received || !r.state.FleetHeld) {
		return
	}
	// The enrollment moves once the attempt that made it ended, and not while it's unknown what an interrupted attempt left.
	if r.mdmEnrollment != nil || r.mdmAttemptPending {
		return
	}
	id, err := r.sys.BindMDMEnrollmentToSystem()
	if err != nil {
		log.Error().Err(err).Msg("windows zero-touch: move mdm enrollment to system")
		return
	}
	r.enrollmentChecked = true
	if id == "" {
		return
	}
	r.seenEnrollmentID = id
	r.recordMovedEnrollment(id)
	r.reportMovedEnrollment(now)
}

// recordMovedEnrollment saves the enrollment found on SYSTEM, before Fleet is told.
func (r *Runner) recordMovedEnrollment(id string) {
	if id == "" || id == r.state.MovedEnrollmentID {
		return
	}
	r.state.MovedEnrollmentID = id
	if err := r.writeState(r.state); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: save state")
	}
}

// reportMovedEnrollment tells Fleet that the moved enrollment is SYSTEM's, at a growing interval while that fails. It reports
// whether Fleet knows.
func (r *Runner) reportMovedEnrollment(now time.Time) bool {
	id := r.state.MovedEnrollmentID
	if id == "" || id == r.state.BoundEnrollmentID {
		return true
	}
	if id != r.reportingEnrollmentID {
		r.reportingEnrollmentID, r.reportDelay, r.reportNextAttempt, r.reportFailingSince = id, 0, time.Time{}, time.Time{}
	}
	if now.Before(r.reportNextAttempt) {
		return false
	}
	if err := r.client.ReportWindowsMDMEnrollmentAccount(fleet.WindowsSystemAccountSID); err != nil {
		r.reportDelay = min(max(2*r.reportDelay, reportRetryMinDelay), reportRetryMaxDelay)
		r.reportNextAttempt = now.Add(r.reportDelay)
		log.Error().Err(err).Dur("retry_in", r.reportDelay).Msg("windows zero-touch: report mdm enrollment moved to system")
		if r.reportFailingSince.IsZero() {
			r.reportFailingSince = now
		}
		return false
	}
	log.Info().Str("enrollment_id", id).Msg("windows zero-touch: mdm enrollment moved to system")
	r.reportDelay, r.reportNextAttempt, r.reportFailingSince = 0, time.Time{}, time.Time{}
	r.state.BoundEnrollmentID = id
	if err := r.writeState(r.state); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: save state")
	}
	return true
}

// setupAccountEnrolled reports whether the MDM enrollment belongs to the setup account, or zero-touch moved it and Fleet doesn't
// know yet.
func (r *Runner) setupAccountEnrolled() bool {
	if r.state.MovedEnrollmentID != "" && r.state.MovedEnrollmentID != r.state.BoundEnrollmentID {
		return true
	}
	_, asSetupAccount, err := r.sys.FleetMDMEnrollment()
	if err != nil {
		log.Error().Err(err).Msg("windows zero-touch: check the mdm enrollment's account")
	}
	return err == nil && asSetupAccount
}

// moveSetupAccountEnrollment moves the MDM enrollment to SYSTEM if it belongs to the setup account, and never another account's.
// It reports whether the enrollment no longer depends on the setup account, and Fleet knows of a move or keptReportGiveUp passed.
func (r *Runner) moveSetupAccountEnrollment(now time.Time) bool {
	_, asSetupAccount, err := r.sys.FleetMDMEnrollment()
	switch {
	case err != nil:
	case asSetupAccount:
		var id string
		if id, err = r.sys.BindMDMEnrollmentToSystem(); err == nil && id == "" {
			err = errors.New("the enrollment belongs to the setup account, but nothing was moved")
		}
		r.recordMovedEnrollment(id)
	case r.state.MovedEnrollmentID != "" && r.state.MovedEnrollmentID != r.state.BoundEnrollmentID:
		// A move Fleet doesn't know of yet: only while that enrollment is still SYSTEM's, not one a kept account made since.
		var onSystem bool
		if onSystem, err = r.sys.MDMEnrollmentOnSystem(); err == nil && !onSystem {
			log.Info().Msg("windows zero-touch: the moved mdm enrollment is gone, not reporting it")
			r.stopReportingMovedEnrollment()
			return true
		}
	}
	if err != nil {
		log.Error().Err(err).Msg("windows zero-touch: move mdm enrollment to system")
		return false
	}
	if r.reportMovedEnrollment(now) {
		return true
	}
	if !r.reportFailingSince.IsZero() && now.Sub(r.reportFailingSince) >= keptReportGiveUp {
		log.Error().Msg("windows zero-touch: gave up telling Fleet that the mdm enrollment moved to system")
		r.stopReportingMovedEnrollment()
		return true
	}
	return false
}

// stopReportingMovedEnrollment stops reporting the moved enrollment. It stays saved as moved, so a power loss that undoes the move
// is still caught.
func (r *Runner) stopReportingMovedEnrollment() {
	r.state.BoundEnrollmentID = r.state.MovedEnrollmentID
	if err := r.writeState(r.state); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: save state")
	}
}

// movedEnrollment is the enrollment zero-touch moved to SYSTEM, also from a fleetd that saved only the reported one.
func (r *Runner) movedEnrollment() string {
	if r.state.MovedEnrollmentID != "" {
		return r.state.MovedEnrollmentID
	}
	return r.state.BoundEnrollmentID
}

// signInDone reports whether Fleet says the end user signed in already, which the sign-in step handles without the page.
func signInDone(cfg *fleet.OrbitWindowsZeroTouch) bool {
	if cfg == nil {
		return false
	}
	switch cfg.Status {
	case fleet.WindowsZeroTouchCompleted, fleet.WindowsZeroTouchFailed:
		return true
	case fleet.WindowsZeroTouchSettingUp:
		return cfg.EndUser != nil && cfg.EndUser.IdPUsername != ""
	}
	return false
}

// reportSetupFailed tells Fleet that setup failed, once, so that Fleet cancels the steps still pending and IT sees it. Errors are
// logged and retried.
func (r *Runner) reportSetupFailed(now time.Time) {
	if r.state.FailedReported || now.Before(r.failedReportNextAttempt) {
		return
	}
	if err := r.client.ReportWindowsZeroTouchResult(fleet.WindowsZeroTouchFailed); err != nil {
		r.failedReportDelay = min(max(2*r.failedReportDelay, reportRetryMinDelay), reportRetryMaxDelay)
		r.failedReportNextAttempt = now.Add(r.failedReportDelay)
		log.Error().Err(err).Dur("retry_in", r.failedReportDelay).Msg("windows zero-touch: report setup failed")
		return
	}
	r.failedReportDelay, r.failedReportNextAttempt = 0, time.Time{}
	r.state.FailedReported = true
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

// SetUpWithZeroTouch reports whether zero-touch set this device up: this fleetd ran it, or found that a reset kept the accounts of
// a device it had set up. Not a zero-touch package installed after Windows setup, or an x64 one on Arm. known is false while
// no decision is saved, as after a failed first start.
func SetUpWithZeroTouch(rootDir string) (setUp, known bool) {
	st, err := readState(filepath.Join(rootDir, dirName))
	if err != nil {
		return false, false
	}
	switch st.Phase {
	case "", phaseUnreadable:
		return false, false
	case PhaseInactive:
		return st.KeptUser, true
	default:
		return true, true
	}
}

func readState(dir string) (State, error) {
	var st State
	b, err := os.ReadFile(filepath.Join(dir, stateFile))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return st, nil
	case err != nil:
		// Fails open, as with a corrupt file: the runner takes the gate down rather than leaving it up without a broker.
		log.Error().Err(err).Msg("windows zero-touch: state file can't be read")
		return State{Phase: phaseUnreadable}, nil
	}
	if err := json.Unmarshal(b, &st); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: state file can't be read")
		return State{Phase: phaseUnreadable}, nil
	}
	if st.Phase == "" {
		// fleetd always saves a phase, so the file was damaged: only a missing file means a first start.
		log.Error().Msg("windows zero-touch: state file has no phase")
		return State{Phase: phaseUnreadable}, nil
	}
	return st, nil
}

func (r *Runner) writeState(st State) error {
	return writeJSON(filepath.Join(r.dir, stateFile), st)
}

func (r *Runner) writeSignInState(st SignInState) error {
	// The password step and a gate that's down have their own tile.
	if r.noAccountNotice && st.Phase != PhaseReady && st.Phase != PhaseDone {
		st.Status = statusNoAccount
	}
	return writeJSON(filepath.Join(r.dir, SignInStateFile), st)
}

func (r *Runner) writeViewConfig(c ViewConfig) error {
	return writeJSON(filepath.Join(r.dir, ViewDir, ViewConfigFile), c)
}

func (r *Runner) readViewConfig() (ViewConfig, error) {
	var c ViewConfig
	b, err := os.ReadFile(filepath.Join(r.dir, ViewDir, ViewConfigFile))
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

// sameSignInPage reports whether two sign-in links differ at most in their sign-in error.
func sameSignInPage(a, b string) bool {
	withoutError := func(raw string) (string, bool) {
		u, err := url.Parse(raw)
		if err != nil || raw == "" {
			return "", false
		}
		q := u.Query()
		q.Del(fleet.WindowsZeroTouchSignInErrorParam)
		u.RawQuery = q.Encode()
		return u.String(), true
	}
	ua, okA := withoutError(a)
	ub, okB := withoutError(b)
	return okA && okB && ua == ub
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
	// The view's waiting page says the same.
	statusWaiting     = "Getting this computer ready. If this takes more than a few minutes, contact your IT team."
	statusUpdating    = "Checking for updates."
	statusSignIn      = "Sign in with your company account to set up this computer."
	statusSetup       = "Setting up this computer. This can take a few minutes."
	statusSetupFailed = "Setup couldn't finish. Contact your IT team."
	// Shown once the gate is down, until a restart brings back Windows' own sign-in options.
	statusEndedEarly = "This computer's setup was canceled. Restart it to sign in."
	statusBrokeOut   = "Fleet's sign-in is turned off. Restart this computer to sign in with a Windows account."
	// statusNoAccount is the notice after a Ctrl+Shift+X that didn't take the gate down.
	statusNoAccount = "This computer doesn't have an account to sign in with. Contact your IT team."
)
