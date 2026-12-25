package update

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fleetdm/fleet/v4/client"
	"github.com/fleetdm/fleet/v4/orbit/pkg/bitlocker"
	"github.com/fleetdm/fleet/v4/orbit/pkg/profiles"
	"github.com/fleetdm/fleet/v4/orbit/pkg/scripts"
	"github.com/fleetdm/fleet/v4/orbit/pkg/windows/windowsmdm"
	fleetscripts "github.com/fleetdm/fleet/v4/pkg/scripts"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/rs/zerolog/log"
)

type runCmdFunc func() error

type checkEnrollmentFunc func() (bool, string, error)

type checkAssignedEnrollmentProfileFunc func(url string) error

// renewEnrollmentProfileConfigReceiver is a kind of middleware that wraps an
// OrbitConfigFetcher and detects if the fleet server sent a notification to
// renew the enrollment profile. If so, it runs the command (as root) to
// bootstrap the renewal of the profile on the device (the user still needs to
// execute some manual steps to accept the new profile).
//
// It ensures only one renewal command is executed at any given time, and that
// it doesn't re-execute the command until a certain amount of time has passed.
type renewEnrollmentProfileConfigReceiver struct {
	// Frequency is the minimum amount of time that must pass between two executions of the profile renewal command.
	Frequency time.Duration

	// for tests, to be able to mock command execution. If nil, will use
	// runRenewEnrollmentProfile.
	runCmdFn runCmdFunc

	// for tests, to be able to mock the function that checks for Fleet
	// enrollment
	checkEnrollmentFn checkEnrollmentFunc

	// for tests, to be able to mock the function that checks for the assigned enrollment profile
	checkAssignedEnrollmentProfileFn checkAssignedEnrollmentProfileFunc

	// ensures only one command runs at a time, protects access to lastRun
	cmdMu   sync.Mutex
	lastRun time.Time

	fleetURL string
}

func ApplyRenewEnrollmentProfileConfigFetcherMiddleware(fetcher OrbitConfigFetcher, frequency time.Duration, fleetURL string) fleet.OrbitConfigReceiver {
	return &renewEnrollmentProfileConfigReceiver{Frequency: frequency, fleetURL: fleetURL}
}

func (h *renewEnrollmentProfileConfigReceiver) Run(config *fleet.OrbitConfig) error {
	if config.Notifications.RenewEnrollmentProfile {
		if h.cmdMu.TryLock() {
			defer h.cmdMu.Unlock()

			// Note that the macOS notification popup will be shown periodically
			// until the Fleet server gets notified that the device is now properly
			// enrolled (after the user's manual steps, and osquery reporting the
			// updated mdm enrollment).
			// See https://github.com/fleetdm/fleet/pull/9409#discussion_r1084382455
			if time.Since(h.lastRun) >= h.Frequency {
				// we perform this check locally on the client too to avoid showing the
				// dialog if the client is enrolled to an MDM server.
				enrollFn := h.checkEnrollmentFn
				if enrollFn == nil {
					enrollFn = profiles.IsEnrolledInMDM
				}
				enrolled, mdmServerURL, err := enrollFn()
				if err != nil {
					log.Error().Err(err).Msg("fetching enrollment status")
					return nil
				}
				if enrolled {
					log.Info().Msgf("a request to renew the enrollment profile was processed but not executed because the host is enrolled into an MDM server with URL: %s", mdmServerURL)
					h.lastRun = time.Now().Add(-h.Frequency).Add(2 * time.Minute)
					return nil
				}

				// we perform this check locally on the client too to avoid showing the
				// dialog if the Fleet enrollment profile has not been assigned to the device in
				// Apple Business.
				assignedFn := h.checkAssignedEnrollmentProfileFn
				if assignedFn == nil {
					assignedFn = profiles.CheckAssignedEnrollmentProfile
				}
				if err := assignedFn(h.fleetURL); err != nil {
					log.Error().Err(err).Msg("checking assigned enrollment profile")
					log.Info().Msg("a request to renew the enrollment profile was processed but not executed because there was an error checking the assigned enrollment profile.")
					// TODO: Design a better way to backoff `profiles show` so that the device doesn't get rate
					// limited by Apple. For now, wait at least 2 minutes before retrying.
					h.lastRun = time.Now().Add(-h.Frequency).Add(2 * time.Minute)
					return nil
				}

				fn := h.runCmdFn
				if fn == nil {
					fn = runRenewEnrollmentProfile
				}
				if err := fn(); err != nil {
					log.Info().Err(err).Msg("calling /usr/bin/profiles to renew enrollment profile failed")
					// TODO: Design a better way to backoff `profiles show` so that the device doesn't get rate
					// limited by Apple. For now, wait at least 2 minutes before retrying.
					h.lastRun = time.Now().Add(-h.Frequency).Add(2 * time.Minute)
					return nil
				}
				h.lastRun = time.Now()
				log.Info().Msg("successfully called /usr/bin/profiles to renew enrollment profile")

			} else {
				log.Debug().Msg("skipped calling /usr/bin/profiles to renew enrollment profile, last run was too recent")
			}
		}
	}
	return nil
}

type execWinAPIFunc func(windowsmdm.EnrollmentArgs) error

type windowsMDMEnrollmentConfigReceiver struct {
	// Frequency is the minimum amount of time that must pass between two
	// executions of the windows MDM enrollment attempt.
	Frequency time.Duration
	// HostUUID is the current host's UUID.
	HostUUID string

	// OrbitNodeKey is the current host's orbit node key.
	nodeKeyGetter OrbitNodeKeyGetter

	// for tests, to be able to mock API commands. If nil, will use
	// windowsmdm.Enroll and windowsmdm.Unenroll respectively.
	execEnrollFn   execWinAPIFunc
	execUnenrollFn execWinAPIFunc

	// ensures only one command runs at a time, protects access to lastXxxRun and
	// isWindowsServer.
	mu              sync.Mutex
	lastEnrollRun   time.Time
	lastUnenrollRun time.Time
	isWindowsServer bool
}

type OrbitNodeKeyGetter interface {
	GetNodeKey() (string, error)
}

func ApplyWindowsMDMEnrollmentFetcherMiddleware(
	frequency time.Duration,
	hostUUID string,
	nodeKeyGetter OrbitNodeKeyGetter,
) fleet.OrbitConfigReceiver {
	return &windowsMDMEnrollmentConfigReceiver{
		Frequency:     frequency,
		HostUUID:      hostUUID,
		nodeKeyGetter: nodeKeyGetter,
	}
}

// Run checks if the fleet server set the "needs windows {un}enrollment" flag
// to true, and executes the command to {un}enroll into Windows MDM (or not, if
// the device is a Windows Server). It also unenrolls the device if the flag
// "needs MDM migration" is set to true, so that the device can then be
// enrolled in Fleet MDM.
func (w *windowsMDMEnrollmentConfigReceiver) Run(cfg *fleet.OrbitConfig) error {
	switch {
	case cfg.Notifications.NeedsProgrammaticWindowsMDMEnrollment:
		w.attemptEnrollment(cfg.Notifications)
	case cfg.Notifications.NeedsProgrammaticWindowsMDMUnenrollment,
		cfg.Notifications.NeedsMDMMigration:
		label := "unenroll"
		if cfg.Notifications.NeedsMDMMigration {
			label = "migrate"
		}
		w.attemptUnenrollment(label)
	}
	return nil
}

func (w *windowsMDMEnrollmentConfigReceiver) attemptEnrollment(notifs fleet.OrbitConfigNotifications) {
	if notifs.WindowsMDMDiscoveryEndpoint == "" {
		log.Info().Err(errors.New("discovery endpoint is missing")).Msg("skipping enrollment, discovery endpoint is empty")
		return
	}

	if w.mu.TryLock() {
		defer w.mu.Unlock()

		// do not enroll Windows Servers, and do not attempt enrollment if the last
		// run is not at least Frequency ago.
		if w.isWindowsServer {
			log.Debug().Msg("skipped calling RegisterDeviceWithManagement to enroll Windows device, device is a server")
			return
		}
		if time.Since(w.lastEnrollRun) <= w.Frequency {
			log.Debug().Msg("skipped calling RegisterDeviceWithManagement to enroll Windows device, last run was too recent")
			return
		}

		nodeKey, err := w.nodeKeyGetter.GetNodeKey()
		if err != nil {
			log.Info().Err(err).Msg("failed to get orbit node key to enroll Windows device")
			return
		}

		fn := w.execEnrollFn
		if fn == nil {
			fn = windowsmdm.Enroll
		}
		args := windowsmdm.EnrollmentArgs{
			DiscoveryURL: notifs.WindowsMDMDiscoveryEndpoint,
			HostUUID:     w.HostUUID,
			OrbitNodeKey: nodeKey,
		}
		if err := fn(args); err != nil {
			if errors.Is(err, windowsmdm.ErrWindowsServer) {
				w.isWindowsServer = true
				log.Info().Msg("device is a Windows Server, skipping enrollment")
			} else {
				log.Info().Err(err).Msg("calling RegisterDeviceWithManagement to enroll Windows device failed")
			}
			return
		}

		w.lastEnrollRun = time.Now()
		log.Info().Msg("successfully called RegisterDeviceWithManagement to enroll Windows device")
	}
}

func (w *windowsMDMEnrollmentConfigReceiver) attemptUnenrollment(actionLabel string) {
	if w.mu.TryLock() {
		defer w.mu.Unlock()

		// do not unenroll Windows Servers, and do not attempt unenrollment if the
		// last run is not at least Frequency ago.
		if w.isWindowsServer {
			log.Debug().Msgf("skipped calling UnregisterDeviceWithManagement to %s Windows device, device is a server", actionLabel)
			return
		}
		if time.Since(w.lastUnenrollRun) <= w.Frequency {
			log.Debug().Msgf("skipped calling UnregisterDeviceWithManagement to %s Windows device, last run was too recent", actionLabel)
			return
		}

		fn := w.execUnenrollFn
		if fn == nil {
			fn = windowsmdm.Unenroll
		}
		// NOTE: args is actually unused by unenrollment, it is just for the
		// function signature consistency.
		args := windowsmdm.EnrollmentArgs{}
		if err := fn(args); err != nil {
			if errors.Is(err, windowsmdm.ErrWindowsServer) {
				w.isWindowsServer = true
				log.Info().Msgf("device is a Windows Server, skipping %s", actionLabel)
			} else {
				log.Info().Err(err).Msgf("calling UnregisterDeviceWithManagement to %s Windows device failed", actionLabel)
			}
			return
		}

		w.lastUnenrollRun = time.Now()
		log.Info().Msgf("successfully called UnregisterDeviceWithManagement to %s Windows device", actionLabel)
	}
}

// execSyncFunc starts an on-demand Windows MDM (OMA-DM) session with the Fleet server. Indirected so tests can mock it; if nil the receiver
// uses windowsmdm.TriggerSync.
type execSyncFunc func() error

// windowsMDMSyncConfigReceiver reacts to the server's WindowsMDMSyncRequest notification by starting an on-demand OMA-DM session, so queued
// Windows MDM commands are delivered without waiting for the device's next scheduled poll. This is what lets the server relax the
// aggressive Windows MDM poll while keeping command latency low.
type windowsMDMSyncConfigReceiver struct {
	// Frequency is the minimum amount of time that must pass between two on-demand sync attempts, so a
	// notification that lingers for a few config polls (before the server observes the command as acked) does
	// not trigger back-to-back sessions.
	Frequency time.Duration

	// for tests, to mock the sync trigger. If nil, uses windowsmdm.TriggerSync.
	execSyncFn execSyncFunc

	// Held for the duration of the async sync goroutine so only one sync runs at a time; also protects lastRun.
	mu      sync.Mutex
	lastRun time.Time

	// attempts counts the syncs started while the server kept requesting one; reset when it stops. Not protected by mu, which is held
	// for the whole sync.
	attempts atomic.Int32
}

// windowsMDMSyncFastAttempts is how many syncs are attempted at the default config poll interval while the server keeps requesting one.
// Past it, attempts follow the slower poll that orbit config nudges allow: newly queued commands are nudged anyway.
const windowsMDMSyncFastAttempts = 3

func ApplyWindowsMDMSyncFetcherMiddleware(frequency time.Duration) fleet.OrbitConfigReceiver {
	return &windowsMDMSyncConfigReceiver{Frequency: frequency}
}

// Run starts an on-demand Windows MDM sync when the server sets WindowsMDMSyncRequest, so queued commands are delivered promptly even when
// the device's OMA-DM poll schedule has been relaxed. It returns immediately; the sync itself runs in the background (see attemptSync).
func (w *windowsMDMSyncConfigReceiver) Run(cfg *fleet.OrbitConfig) error {
	if !cfg.Notifications.WindowsMDMSyncRequest {
		w.attempts.Store(0)
		return nil
	}
	w.attemptSync()
	return nil
}

// QuietNotifications stops WindowsMDMSyncRequest from holding the config poll at its default interval once several syncs haven't cleared
// it, e.g. a failing deviceenroller or a command the device never acks (see client.NotificationQuieter).
func (w *windowsMDMSyncConfigReceiver) QuietNotifications(n *fleet.OrbitConfigNotifications) {
	if w.attempts.Load() >= windowsMDMSyncFastAttempts {
		n.WindowsMDMSyncRequest = false
	}
}

func (w *windowsMDMSyncConfigReceiver) attemptSync() {
	// TryLock keeps a single sync in flight: if one is already running, drop this attempt instead of piling up sessions.
	if !w.mu.TryLock() {
		return
	}

	// do not attempt a sync if the last run is not at least Frequency ago.
	if time.Since(w.lastRun) <= w.Frequency {
		log.Debug().Msg("skipped on-demand Windows MDM sync, last run was too recent")
		w.mu.Unlock()
		return
	}

	fn := w.execSyncFn
	if fn == nil {
		fn = windowsmdm.TriggerSync
	}
	w.attempts.Add(1)

	// Run the sync in the background so deviceenroller latency never gates the config-receiver loop
	go func() {
		defer w.mu.Unlock()
		if err := fn(); err != nil {
			// lastRun is intentionally not updated on failure, so the next config poll retries while the command is still queued (matches the
			// enrollment receiver's behavior).
			log.Info().Err(err).Msg("triggering on-demand Windows MDM sync failed")
			return
		}
		w.lastRun = time.Now()
		log.Info().Msg("triggered on-demand Windows MDM sync")
	}()
}

type runScriptsConfigReceiver struct {
	// ScriptsExecutionEnabled indicates if this agent allows scripts execution.
	// If it doesn't, scripts are not executed, but a response is returned to the
	// Fleet server so it knows the agent processed the request. Note that this
	// should be set to the value of the --enable-scripts command-line flag. An
	// additional, dynamic check is done automatically by the
	// runScriptsConfigReceiver if this field is false to get the value from the
	// MDM configuration profile.
	ScriptsExecutionEnabled bool

	// ScriptsClient is the client to use to fetch the script to execute and save
	// back its results.
	ScriptsClient scripts.Client

	// the dynamic scripts enabled check is done to check via mdm configuration
	// profile if the host is allowed to run dynamic scripts. It is only done
	// on macos and only if ScriptsExecutionEnabled is false.
	dynamicScriptsEnabled              atomic.Bool
	dynamicScriptsEnabledCheckInterval time.Duration
	// for tests, if set will use this instead of profiles.GetFleetdConfig.
	testGetFleetdConfig func() (*fleet.MDMAppleFleetdConfig, error)

	// for tests, to be able to mock command execution. If nil, will use
	// (scripts.Runner{...}).Run. To help with testing, the function receives as
	// argument the scripts.Runner value that would've executed the call.
	runScriptsFn func(*scripts.Runner, []string) error

	// ensures only one script execution runs at a time
	mu sync.Mutex

	rootDirPath string
}

func ApplyRunScriptsConfigFetcherMiddleware(
	scriptsEnabled bool, scriptsClient scripts.Client, rootDirPath string,
) (fleet.OrbitConfigReceiver, func() bool) {
	scriptsFetcher := &runScriptsConfigReceiver{
		ScriptsExecutionEnabled:            scriptsEnabled,
		ScriptsClient:                      scriptsClient,
		dynamicScriptsEnabledCheckInterval: 5 * time.Minute,
		rootDirPath:                        rootDirPath,
	}
	// start the dynamic check for scripts enabled if required
	scriptsFetcher.runDynamicScriptsEnabledCheck()
	return scriptsFetcher, scriptsFetcher.scriptsEnabled
}

func (h *runScriptsConfigReceiver) runDynamicScriptsEnabledCheck() {
	getFleetdConfig := h.testGetFleetdConfig
	if getFleetdConfig == nil {
		getFleetdConfig = profiles.GetFleetdConfig
	}

	// only run on macos and only if scripts are disabled by default for the
	// agent (but always run if a test get fleetd config function is set).
	if (runtime.GOOS == "darwin" && !h.ScriptsExecutionEnabled) || (h.testGetFleetdConfig != nil) {
		go func() {
			runCheck := func() {
				cfg, err := getFleetdConfig()
				if err != nil {
					if err != profiles.ErrNotImplemented {
						// note that an unenrolled host will not return an error, it will
						// return the zero-value struct, so this logging should not be too
						// noisy unless something goes wrong.
						log.Info().Err(err).Msg("get fleetd configuration failed")
					}
					return
				}
				h.dynamicScriptsEnabled.Store(cfg.EnableScripts)
			}

			// check immediately at startup, before checking at the interval
			runCheck()

			// check every minute
			for range time.Tick(h.dynamicScriptsEnabledCheckInterval) {
				runCheck()
			}
		}()
	}
}

// GetConfig calls the wrapped Fetcher's GetConfig method, and if the fleet
// server sent a list of scripts to execute, starts a goroutine to execute
// them.
func (h *runScriptsConfigReceiver) Run(cfg *fleet.OrbitConfig) error {
	timeout := fleetscripts.MaxHostExecutionTime
	if cfg.ScriptExeTimeout > 0 {
		timeout = time.Duration(cfg.ScriptExeTimeout) * time.Second
	}

	if runtime.GOOS == "darwin" {
		if cfg.Notifications.RunSetupExperience && !CanRun(h.rootDirPath, "swiftDialog", SwiftDialogMacOSTarget) {
			log.Info().Msg("exiting scripts config runner early during setup experience: swiftDialog is not installed")
			return nil
		}
	}

	if len(cfg.Notifications.PendingScriptExecutionIDs) > 0 {
		log.Info().Msgf("received notification to run scripts %v", cfg.Notifications.PendingScriptExecutionIDs)

		if h.mu.TryLock() {
			log.Info().Msgf("proceeding to run scripts %v", cfg.Notifications.PendingScriptExecutionIDs)

			runner := &scripts.Runner{
				ScriptExecutionEnabled: h.scriptsEnabled(),
				Client:                 h.ScriptsClient,
				ScriptExecutionTimeout: timeout,
			}
			fn := runner.Run
			if h.runScriptsFn != nil {
				fn = func(execIDs []string) error {
					return h.runScriptsFn(runner, execIDs)
				}
			}

			go func() {
				defer h.mu.Unlock()

				if err := fn(cfg.Notifications.PendingScriptExecutionIDs); err != nil {
					log.Info().Err(err).Msg("running scripts failed")
					return
				}
				log.Info().Msgf("running scripts %v succeeded", cfg.Notifications.PendingScriptExecutionIDs)
			}()
		}
	}
	return nil
}

func (h *runScriptsConfigReceiver) scriptsEnabled() bool {
	// scripts are always enabled if the agent is started with the
	// --enable-scripts flag. If it is not started with this flag, then
	// scripts are enabled only if the mdm profile says so.
	return h.ScriptsExecutionEnabled || h.dynamicScriptsEnabled.Load()
}

type DiskEncryptionKeySetter interface {
	SetOrUpdateDiskEncryptionKey(diskEncryptionStatus fleet.OrbitHostDiskEncryptionKeyPayload) error
	// SetOrUpdateDiskEncryptionProtection reports the outcome of an attempt to restore protection.
	SetOrUpdateDiskEncryptionProtection(outcome fleet.DiskEncryptionProtectionOutcome, clientError string) error
	// GetServerCapabilities reports what the server supports.
	GetServerCapabilities() fleet.CapabilityMap
	// GetDiskEncryptionPINDetails collects the startup PIN the end user submitted. It hands out each PIN only once.
	GetDiskEncryptionPINDetails() (pin, requestUUID string, err error)
	// SetDiskEncryptionPINResult reports whether the PIN collected with requestUUID was applied.
	SetDiskEncryptionPINResult(requestUUID string, outcome fleet.BitLockerPINRequestStatus, clientError string) error
}

// execEncryptVolumeFunc handles the encryption of a volume identified by its
// string identifier (e.g., "C:").
//
// It returns a string representing the recovery key and an error if any occurs during the process.
type execEncryptVolumeFunc func(volumeID string) (recoveryKey string, err error)

// execGetEncryptionStatusFunc retrieves the encryption status of all volumes
// managed by Bitlocker.
//
// It returns a slice of bitlocker.VolumeStatus, each representing the
// encryption status of a volume, and an error if the operation fails.
type execGetEncryptionStatusFunc func() (status []bitlocker.VolumeStatus, err error)

// execHasBootUnsealProtectorFunc reports whether the volume has a protector able to unseal the key at boot.
type execHasBootUnsealProtectorFunc func(volumeID string) (bool, error)

// execHasRecoveryPasswordFunc reports whether the volume has a 48-digit recovery password protector.
type execHasRecoveryPasswordFunc func(volumeID string) (bool, error)

// execGetRecoveryPasswordFunc returns how many 48-digit recovery passwords the volume has, and the password if it is the
// only one.
type execGetRecoveryPasswordFunc func(volumeID string) (password string, count int, err error)

// execAddTPMProtectorFunc adds a TPM-only protector.
type execAddTPMProtectorFunc func(volumeID string) error

// execEnableProtectionFunc turns protection back on for an encrypted volume.
type execEnableProtectionFunc func(volumeID string) error

// execRotateRecoveryKeyFunc rotates the recovery key on an already-encrypted volume.
// It adds a new recovery key protector, removes old ones, and returns the new key.
type execRotateRecoveryKeyFunc func(volumeID string) (string, error)

// execResumeConversionFunc resumes a conversion that is paused on the volume.
type execResumeConversionFunc func(volumeID string) error

// execSetTPMAndPINProtectorFunc applies an end user's startup PIN to the volume. A failure is a *bitlocker.PINError.
type execSetTPMAndPINProtectorFunc func(volumeID, pin string) error

// pinOutcome is what the agent reports back for a collected startup PIN.
type pinOutcome struct {
	requestUUID string
	outcome     fleet.BitLockerPINRequestStatus
	clientError string
}

type windowsMDMBitlockerConfigReceiver struct {
	// Frequency is the minimum amount of time that must pass between two
	// executions of the windows MDM enrollment attempt.
	Frequency time.Duration

	// Bitlocker Operation Results
	EncryptionResult DiskEncryptionKeySetter

	// encryptionRetryAfter throttles the encrypt/rotate path after it succeeds. It only has to outlast the server
	// asking again from a read taken before the escrow landed, so it is short.
	encryptionRetryAfter time.Time

	// pendingRecoveryKey holds a rotated recovery key that was not yet
	// successfully escrowed to Fleet. On subsequent ticks, orbit retries
	// the escrow without rotating again, avoiding orphan protectors.
	pendingRecoveryKey string

	// confirmKeyAfter is when to retry a failed confirmation of the volume's recovery key if the server has stopped
	// asking by then. It is zero unless a confirmation failed and the volume has had no new key since.
	confirmKeyAfter time.Time

	// ensures only one script execution runs at a time
	mu sync.Mutex

	// execEncryptVolumeFn handles volume encryption. Set by the middleware from the COMWorker, or overridden in tests.
	execEncryptVolumeFn execEncryptVolumeFunc

	// execGetEncryptionStatusFn retrieves encryption status. Set by the middleware from the COMWorker, or overridden in tests.
	execGetEncryptionStatusFn execGetEncryptionStatusFunc

	// execRotateRecoveryKeyFn rotates the recovery key on an already-encrypted volume.
	execRotateRecoveryKeyFn execRotateRecoveryKeyFunc

	// execGetRecoveryPasswordFn reads the volume's only recovery password. Set by the middleware from the COMWorker, or overridden in tests.
	execGetRecoveryPasswordFn execGetRecoveryPasswordFunc

	// execResumeConversionFn resumes a paused conversion. Set by the middleware from the COMWorker, or overridden in tests.
	execResumeConversionFn execResumeConversionFunc

	// Protection-restore hooks. Set by the middleware from the COMWorker, or overridden in tests.
	execHasBootUnsealProtectorFn execHasBootUnsealProtectorFunc
	execHasRecoveryPasswordFn    execHasRecoveryPasswordFunc
	execAddTPMProtectorFn        execAddTPMProtectorFunc
	execEnableProtectionFn       execEnableProtectionFunc

	// execSetTPMAndPINProtectorFn applies the end user's startup PIN.
	execSetTPMAndPINProtectorFn execSetTPMAndPINProtectorFunc

	// heldPINOutcome is a PIN outcome the server has not accepted yet. It is retried on later polls until the server
	// records it or no longer wants it. It does not survive a restart.
	heldPINOutcome *pinOutcome

	// restartPendingFn reports whether a restart is staged. Overridden in tests.
	restartPendingFn func() (bool, error)

	// protectionRetryAfter throttles the protection restore path. A host that cannot be repaired, because policy forbids a
	// TPM-only protector or the TPM is not ready, would otherwise retry on every config poll forever.
	protectionRetryAfter time.Time
}

func ApplyWindowsMDMBitlockerFetcherMiddleware(
	frequency time.Duration,
	encryptionResult DiskEncryptionKeySetter,
	comWorker *bitlocker.COMWorker,
) fleet.OrbitConfigReceiver {
	return &windowsMDMBitlockerConfigReceiver{
		Frequency:                    frequency,
		EncryptionResult:             encryptionResult,
		execEncryptVolumeFn:          comWorker.EncryptVolume,
		execGetEncryptionStatusFn:    comWorker.GetEncryptionStatus,
		execRotateRecoveryKeyFn:      comWorker.RotateRecoveryKey,
		execGetRecoveryPasswordFn:    comWorker.GetRecoveryPassword,
		execResumeConversionFn:       comWorker.ResumeConversion,
		execHasBootUnsealProtectorFn: comWorker.HasBootUnsealProtector,
		execHasRecoveryPasswordFn:    comWorker.HasRecoveryPassword,
		execAddTPMProtectorFn:        comWorker.AddTPMProtector,
		execEnableProtectionFn:       comWorker.EnableProtection,
		execSetTPMAndPINProtectorFn:  comWorker.SetTPMAndPINProtector,
	}
}

// NeedsFrequentPolling reports whether a PIN outcome, a recovery key, or a recovery key confirmation is held for retry
// on later config runs (see client.FrequentPoller).
func (w *windowsMDMBitlockerConfigReceiver) NeedsFrequentPolling() bool {
	if !w.mu.TryLock() {
		// Busy with an operation whose result may need retrying.
		return true
	}
	defer w.mu.Unlock()
	return w.heldPINOutcome != nil || w.pendingRecoveryKey != "" || !w.confirmKeyAfter.IsZero()
}

// GetConfig calls the wrapped Fetcher's GetConfig method, and if the fleet
// server set the "EnforceBitLockerEncryption" flag to true, executes the command
// to attempt BitlockerEncryption (or not, if the device is a Windows Server).
func (w *windowsMDMBitlockerConfigReceiver) Run(cfg *fleet.OrbitConfig) error {
	// Before the branches below, which return early: the server times a collected PIN out an hour after the agent took it,
	// so try to resend it.
	if w.mu.TryLock() {
		w.retryHeldPINOutcome()
		w.mu.Unlock()
	}

	if cfg.Notifications.EnforceBitLockerEncryption {
		if w.mu.TryLock() {
			defer w.mu.Unlock()

			w.attemptBitlockerEncryption(cfg.Notifications.BitLockerKeyEscrowed)
		}
		return nil
	}

	if w.mu.TryLock() {
		retried := w.finishRecoveryKeyConfirmation(cfg.Notifications.BitLockerKeyEscrowed)
		w.mu.Unlock()
		if retried {
			return nil
		}
	}

	if cfg.Notifications.EnableBitLockerProtection {
		if w.mu.TryLock() {
			defer w.mu.Unlock()
			w.attemptEnableBitlockerProtection()
		}
		return nil
	}

	// A PIN can only be applied to a protected, fully encrypted volume, so it waits until neither branch above applies.
	if w.mu.TryLock() {
		defer w.mu.Unlock()
		w.retryHeldRecoveryKeyEscrow()
		if cfg.Notifications.BitLockerPINRequestPending {
			w.attemptSetBitLockerPIN()
		}
	}

	return nil
}

// attemptSetBitLockerPIN collects the startup PIN the end user submitted from the My device page, applies it, and
// reports the outcome. Collecting is destructive, so every path after it reports, which is also how the waiting page
// learns why a PIN could not be set.
func (w *windowsMDMBitlockerConfigReceiver) attemptSetBitLockerPIN() {
	pin, requestUUID, err := w.EncryptionResult.GetDiskEncryptionPINDetails()
	if err != nil {
		if client.IsNotFoundErr(err) {
			log.Debug().Msg("no BitLocker startup PIN left to collect")
			return
		}
		log.Error().Err(err).Msg("could not collect the BitLocker startup PIN, will retry")
		return
	}

	outcome := pinOutcome{requestUUID: requestUUID, outcome: fleet.BitLockerPINRequestSet}
	if err := w.setBitLockerPIN(pin); err != nil {
		log.Error().Err(err).Msg("could not set the BitLocker startup PIN")
		outcome.outcome = fleet.BitLockerPINRequestFailed
		outcome.clientError = bitlocker.PINReasonNotFinished
		if pinErr, ok := errors.AsType[*bitlocker.PINError](err); ok {
			outcome.clientError = pinErr.Reason
		}
	} else {
		log.Info().Msg("set the BitLocker startup PIN")
	}
	w.reportPINOutcome(outcome)
}

func (w *windowsMDMBitlockerConfigReceiver) setBitLockerPIN(pin string) error {
	// Checking for server here is defense in depth, just in case the flow gets here.
	isServer, err := windowsmdm.IsWindowsServer()
	if err != nil {
		return fmt.Errorf("checking if the host is a Windows server: %w", err)
	}
	if isServer {
		return &bitlocker.PINError{Reason: bitlocker.PINReasonWindowsServer}
	}
	return w.execSetTPMAndPINProtectorFn("C:", pin)
}

// reportPINOutcome sends a PIN outcome to the server, holding it for a later poll when the server cannot be reached.
func (w *windowsMDMBitlockerConfigReceiver) reportPINOutcome(outcome pinOutcome) {
	err := w.EncryptionResult.SetDiskEncryptionPINResult(outcome.requestUUID, outcome.outcome, outcome.clientError)
	switch {
	case err == nil:
		w.heldPINOutcome = nil
	case client.IsNotFoundErr(err):
		// The submission was settled or superseded, so the server will never accept this outcome.
		log.Warn().Err(err).Msgf("Fleet no longer expects the BitLocker PIN outcome %q, dropping it", outcome.outcome)
		w.heldPINOutcome = nil
	default:
		log.Error().Err(err).Msgf("could not report the BitLocker PIN outcome %q to Fleet, will retry", outcome.outcome)
		w.heldPINOutcome = &outcome
	}
}

func (w *windowsMDMBitlockerConfigReceiver) retryHeldPINOutcome() {
	if w.heldPINOutcome == nil {
		return
	}
	log.Info().Msgf("retrying the held BitLocker PIN outcome %q", w.heldPINOutcome.outcome)
	w.reportPINOutcome(*w.heldPINOutcome)
}

// retryHeldRecoveryKeyEscrow sends a recovery key that fleetd rotated but could not escrow, when the server is no longer
// asking for anything. Rotating also adds a boot protector, and the server stops asking for the repair once it sees one,
// so without this the key would never reach Fleet and the admin would be left holding a key the volume no longer accepts.
func (w *windowsMDMBitlockerConfigReceiver) retryHeldRecoveryKeyEscrow() {
	if w.pendingRecoveryKey == "" || time.Now().Before(w.protectionRetryAfter) {
		return
	}
	if err := w.updateFleetServer(w.pendingRecoveryKey, nil); err != nil {
		log.Error().Err(err).Msg("could not escrow the held recovery key, will retry")
		w.protectionRetryAfter = time.Now().Add(w.Frequency)
		return
	}
	log.Info().Msg("escrowed a recovery key held from an earlier rotation")
	w.pendingRecoveryKey = ""
}

// finishRecoveryKeyConfirmation retries a confirmation that failed before the server stopped asking. Without it, a server
// holding the key from before the volume was encrypted again outside Fleet would keep that key. A server that asks
// for nothing and doesn't say that it holds a key no longer manages the disk, so its key isn't read.
// It returns whether it tried, in which case the volume is left alone until the next run.
func (w *windowsMDMBitlockerConfigReceiver) finishRecoveryKeyConfirmation(keyEscrowed bool) bool {
	if !keyEscrowed {
		w.confirmKeyAfter = time.Time{}
		return false
	}
	// A held rotated key goes first, so that it can't overwrite the volume's current key later.
	if w.confirmKeyAfter.IsZero() || w.pendingRecoveryKey != "" ||
		time.Now().Before(w.confirmKeyAfter) || time.Now().Before(w.encryptionRetryAfter) {
		return false
	}
	w.attemptBitlockerEncryption(keyEscrowed)
	if !w.confirmKeyAfter.IsZero() {
		w.confirmKeyAfter = time.Now().Add(w.Frequency)
	}
	return true
}

// protectionSuccessBackoff is how long the agent waits after successfully restoring protection. It only has to outlast
// the server asking again from a stale host_disks read, which the refetch requested by a restored report collapses to
// seconds, so it is deliberately far shorter than the failure backoff.
const protectionSuccessBackoff = 5 * time.Minute

// encryptionSuccessBackoff is how long the agent waits after a successful encryption, rotation, or escrow. It exists
// only so that a server request built from a read taken before the escrow landed does not make the agent rotate a
// second time and churn the volume's protectors, so it does not need to be long. The server keeps asking until osquery
// reports the volume encrypted, so this is also how often the agent sends an unchanged key until then.
const encryptionSuccessBackoff = 5 * time.Minute

const (
	repairCostNoBootProtector = "so the volume still has nothing that can unseal it at boot"
	repairCostNoWorkingKey    = "so Fleet does not hold a working recovery key for it"
)

// repairFailureCost describes what a failed repair step cost the host. With protection off, the repair always stops
// before re-enabling it. With protection already on, the volume stays protected and misses only what the step provides.
func repairFailureCost(protectionAlreadyOn bool, protectedVolumeCost string) string {
	if !protectionAlreadyOn {
		return "so protection was not re-enabled"
	}
	return protectedVolumeCost
}

// attemptEnableBitlockerProtection turns protection back on for a volume that is encrypted but unprotected.
func (w *windowsMDMBitlockerConfigReceiver) attemptEnableBitlockerProtection() {
	if now := time.Now(); now.Before(w.protectionRetryAfter) {
		log.Info().Msgf("skipped BitLocker protection restore, next attempt after %s",
			w.protectionRetryAfter.Format(time.RFC3339))
		return
	}

	if isServer, err := windowsmdm.IsWindowsServer(); isServer || err != nil {
		if err != nil {
			log.Error().Err(err).Msg("checking if the host is a Windows server")
		}
		return
	}

	const targetVolume = "C:"

	status, err := w.getEncryptionStatusForVolume(targetVolume)
	if err != nil || status == nil {
		log.Error().Err(err).Msgf("cannot read encryption status for %s, not restoring protection", targetVolume)
		// Deliberately no outcome report: an unreadable status is not evidence of anything.
		w.protectionRetryAfter = time.Now().Add(w.Frequency)
		return
	}

	// Require the volume to be fully encrypted. Nothing below is safe or meaningful on a volume mid-conversion.
	if status.ConversionStatus != bitlocker.ConversionStatusFullyEncrypted {
		log.Info().Msgf("not restoring protection, volume %s is not fully encrypted (conversion status: %d)",
			targetVolume, status.ConversionStatus)
		return
	}

	// Protection being on does not mean the volume is healthy. Deleting the TPM and TPM+PIN protectors leaves protection
	// on with only a recovery password, and that volume boots straight to the 48-digit prompt.
	protectionAlreadyOn := status.ProtectionStatus != bitlocker.ProtectionStatusOff

	if !protectionAlreadyOn {
		// Defer while a restart is staged, because enabling protection re-seals the key to the current boot measurements and a staged
		// update would then change them. A pending restart is the actionable fact even when the protector state cannot be read.
		restartPending := w.restartPendingFn
		if restartPending == nil {
			restartPending = isRestartPending
		}
		if pending, err := restartPending(); err != nil {
			log.Error().Err(err).Msg("cannot determine whether a restart is pending, not restoring protection")
			w.reportProtectionOutcome(fleet.DiskEncryptionProtectionFailed,
				fmt.Sprintf("could not determine whether a restart is pending: %v", err))
			w.protectionRetryAfter = time.Now().Add(w.Frequency)
			return
		} else if pending {
			log.Info().Msg("a restart is pending, deferring BitLocker protection restore until after it")
			w.reportProtectionOutcome(fleet.DiskEncryptionProtectionDeferred,
				"a restart is pending on this host; protection will be restored after it completes")
			w.protectionRetryAfter = time.Now().Add(w.Frequency)
			return
		}
	}

	// Never enable protection on a volume that cannot unseal at boot, adding a TPM if absent.
	hasProtector, err := w.execHasBootUnsealProtectorFn(targetVolume)
	if err != nil {
		log.Error().Err(err).Msg("cannot determine whether a boot protector is present, not restoring protection")
		w.reportProtectionOutcome(fleet.DiskEncryptionProtectionFailed,
			fmt.Sprintf("could not determine whether a boot protector is present: %v", err))
		w.protectionRetryAfter = time.Now().Add(w.Frequency)
		return
	}
	// A held recovery key means a previous pass rotated but could not escrow it, so there is still work to do even
	// though the volume now looks healthy.
	if hasProtector && protectionAlreadyOn && w.pendingRecoveryKey == "" {
		log.Debug().Msg("BitLocker protection is already on and the volume can unseal at boot, nothing to repair")
		w.protectionRetryAfter = time.Now().Add(w.Frequency)
		return
	}

	// Whatever disturbed this volume's protectors may have taken the recovery password with it. Only rotate when the recovery
	// password is actually gone. This does not cover a recovery password that was replaced rather than removed. Fleet would still
	// hold a stale key, because it only knows it can decrypt the value it stored, never that the volume still accepts it. Recording
	// the protector GUID at escrow time would close that gap. Tracked as https://github.com/fleetdm/fleet/issues/40430
	if w.pendingRecoveryKey == "" {
		hasRecoveryPassword, err := w.execHasRecoveryPasswordFn(targetVolume)
		if err != nil {
			// Unknown is treated as missing. A needless rotation costs an escrow; a missing recovery password can cost the disk.
			log.Warn().Err(err).Msg("cannot determine whether a recovery password is present, rotating to be sure")
			hasRecoveryPassword = false
		}
		if !hasRecoveryPassword {
			log.Info().Msgf("no recovery password on %s, rotating before restoring protection", targetVolume)
			recoveryKey, err := w.execRotateRecoveryKeyFn(targetVolume)
			if err != nil {
				log.Error().Err(err).Msg("could not rotate the recovery key, not restoring protection")
				// Rotation fails before it adds a boot protector, so on a protected volume the protector is still missing.
				cost := repairFailureCost(protectionAlreadyOn, repairCostNoBootProtector)
				w.reportProtectionOutcome(fleet.DiskEncryptionProtectionFailed,
					fmt.Sprintf("could not rotate the recovery key, %s: %v", cost, err))
				w.protectionRetryAfter = time.Now().Add(w.Frequency)
				return
			}
			// Hold it before attempting the escrow, so a failure below leaves the key recoverable on the next pass.
			w.pendingRecoveryKey = recoveryKey
			w.confirmKeyAfter = time.Time{}
		}
	}
	if w.pendingRecoveryKey != "" {
		if err := w.updateFleetServer(w.pendingRecoveryKey, nil); err != nil {
			// The key stays held. The next pass retries it, or retryHeldRecoveryKeyEscrow does once the server stops asking.
			// Rotation deletes the previous recovery passwords, so whatever key Fleet stored no longer unlocks the volume.
			log.Error().Err(err).Msg("could not escrow the rotated recovery key, not restoring protection")
			cost := repairFailureCost(protectionAlreadyOn, repairCostNoWorkingKey)
			w.reportProtectionOutcome(fleet.DiskEncryptionProtectionFailed,
				fmt.Sprintf("could not send the rotated recovery key to Fleet, %s: %v", cost, err))
			w.protectionRetryAfter = time.Now().Add(w.Frequency)
			return
		}
		w.pendingRecoveryKey = ""
	}

	// A rotation above may already have added the TPM protector, which the add treats as success.
	if !hasProtector {
		log.Info().Msg("no protector can unseal this volume at boot, adding a TPM protector before restoring protection")
		if err := w.execAddTPMProtectorFn(targetVolume); err != nil {
			// Policy can forbid a TPM-only protector, in which case a startup PIN has to be enrolled by the end user
			// and Fleet cannot repair this host.
			log.Error().Err(err).Msg("could not add a TPM protector, not restoring protection")
			cost := repairFailureCost(protectionAlreadyOn, repairCostNoBootProtector)
			w.reportProtectionOutcome(fleet.DiskEncryptionProtectionFailed,
				fmt.Sprintf("could not add a TPM protector, %s: %v", cost, err))
			w.protectionRetryAfter = time.Now().Add(w.Frequency)
			return
		}
	}

	// Finally, enable protection, unless it was on the whole time and only a protector was missing.
	if !protectionAlreadyOn {
		if err := w.execEnableProtectionFn(targetVolume); err != nil {
			log.Error().Err(err).Msg("failed to restore BitLocker protection")
			w.reportProtectionOutcome(fleet.DiskEncryptionProtectionFailed, err.Error())
			w.protectionRetryAfter = time.Now().Add(w.Frequency)
			return
		}
		log.Info().Msgf("restored BitLocker protection on %s", targetVolume)
	} else {
		log.Info().Msgf("restored a boot protector on %s, protection was already on", targetVolume)
	}
	w.reportProtectionOutcome(fleet.DiskEncryptionProtectionRestored, "")
	w.protectionRetryAfter = time.Now().Add(protectionSuccessBackoff)
}

// reportProtectionOutcome tells the server what happened
func (w *windowsMDMBitlockerConfigReceiver) reportProtectionOutcome(outcome fleet.DiskEncryptionProtectionOutcome, clientError string) {
	if w.EncryptionResult == nil {
		return
	}
	if outcome != fleet.DiskEncryptionProtectionRestored && clientError == "" {
		// The server rejects a blank reason, which would drop the outcome entirely. An unhelpful reason still beats none.
		clientError = fmt.Sprintf("BitLocker protection was not re-enabled (%s), but the agent reported no reason", outcome)
	}
	if err := w.EncryptionResult.SetOrUpdateDiskEncryptionProtection(outcome, clientError); err != nil {
		log.Error().Err(err).Msgf("failed to report disk encryption protection outcome %q to Fleet", outcome)
	}
}

// attemptBitlockerEncryption encrypts the volume, or escrows the recovery key of one that is already encrypted.
// keyEscrowed is whether the server says it holds a working key for this host.
func (w *windowsMDMBitlockerConfigReceiver) attemptBitlockerEncryption(keyEscrowed bool) {
	if now := time.Now(); now.Before(w.encryptionRetryAfter) {
		log.Info().Msgf("skipped BitLocker encryption, next attempt after %s", w.encryptionRetryAfter.Format(time.RFC3339))
		return
	}

	// Windows servers are not supported. Check and skip if that's the case.
	if isServer, err := windowsmdm.IsWindowsServer(); isServer || err != nil {
		if err != nil {
			log.Error().Err(err).Msg("checking if the host is a Windows server")
		} else {
			log.Debug().Msg("device is a Windows Server, encryption is not going to be performed")
		}
		return
	}

	// If a previous encryption or rotation succeeded but escrow failed,
	// retry the escrow with the cached key. This runs before all other
	// checks because the escrow is just a server API call that doesn't
	// touch the disk -- it should succeed even during encryption in progress
	// or when WMI status is transiently unavailable.
	if w.pendingRecoveryKey != "" {
		log.Debug().Msg("retrying escrow of previously rotated recovery key")
		if serverErr := w.updateFleetServer(w.pendingRecoveryKey, nil); serverErr != nil {
			log.Error().Err(serverErr).Msg("failed to escrow cached recovery key to Fleet Server")
			return
		}
		w.pendingRecoveryKey = ""
		w.encryptionRetryAfter = time.Now().Add(encryptionSuccessBackoff)
		return
	}

	const targetVolume = "C:"
	encryptionStatus, err := w.getEncryptionStatusForVolume(targetVolume)
	if err != nil || encryptionStatus == nil {
		// An unreadable status is not evidence that the volume is unencrypted.
		log.Error().Err(err).Msgf("cannot read encryption status for %s, taking no action on the volume", targetVolume)
		if keyEscrowed {
			w.confirmKeyAfter = time.Now()
		}
		return
	}

	// A conversion that is running will finish on its own, so waiting is right. A conversion that is *paused* will not:
	// it holds until something resumes it.
	switch encryptionStatus.ConversionStatus {
	case bitlocker.ConversionStatusEncryptionInProgress, bitlocker.ConversionStatusDecryptionInProgress:
		log.Debug().Msgf("skipping encryption as the disk is not available. Disk conversion status: %d", encryptionStatus.ConversionStatus)
		return

	case bitlocker.ConversionStatusEncryptionPaused:
		// This is the conversion Fleet wants, so resume it rather than reporting a problem the agent can fix itself.
		log.Info().Msgf("BitLocker encryption is paused on %s, resuming it", targetVolume)
		if err := w.execResumeConversionFn(targetVolume); err != nil {
			log.Error().Err(err).Msg("could not resume the paused BitLocker encryption")
			w.reportKeylessError(
				fmt.Errorf("BitLocker encryption is paused on this host and could not be resumed: %w", err),
				"the paused encryption")
			// A volume that refuses to resume will refuse again in 30 seconds, so back off rather than repeating the
			// COM call and the same error report on every config poll.
			w.encryptionRetryAfter = time.Now().Add(w.Frequency)
			return
		}
		// The volume is converting again; the next pass sees it in progress and waits.
		w.encryptionRetryAfter = time.Now().Add(encryptionSuccessBackoff)
		return

	case bitlocker.ConversionStatusDecryptionPaused:
		// Resuming would finish the decryption Fleet is trying to prevent, and encrypting is refused with
		// FVE_E_NOT_DECRYPTED while the volume is partly decrypted. Report it and let an admin decide.
		log.Warn().Msgf("BitLocker decryption is paused on %s, which Fleet will not resume or override", targetVolume)
		w.reportKeylessError(errors.New(
			"a BitLocker decryption is paused on this host. Fleet cannot encrypt the disk until the decryption is resumed and completed, or the volume is re-encrypted",
		), "the paused decryption")
		// Only a person can clear this, and the server keeps asking regardless, so back off.
		w.encryptionRetryAfter = time.Now().Add(w.Frequency)
		return
	}

	if encryptionStatus.ConversionStatus == bitlocker.ConversionStatusFullyEncrypted && keyEscrowed {
		w.ensureBootProtector(targetVolume)
		if w.confirmRecoveryKey(targetVolume) {
			return
		}
	}

	// If the disk is already encrypted, rotate the recovery key instead of
	// decrypting and re-encrypting. This adds a new Fleet-managed recovery key
	// protector, removes old ones, and escrows the new key. This matches how other MDMs
	// handle pre-encrypted disks.
	if encryptionStatus.ConversionStatus == bitlocker.ConversionStatusFullyEncrypted {
		log.Debug().Msg("disk is already encrypted, rotating recovery key")

		recoveryKey, err := w.execRotateRecoveryKeyFn(targetVolume)
		if err != nil {
			log.Error().Err(err).Msg("recovery key rotation failed")
			if serverErr := w.updateFleetServer("", err); serverErr != nil {
				log.Error().Err(serverErr).Msg("failed to send key rotation failure to Fleet Server")
			}
			return
		}
		w.confirmKeyAfter = time.Time{}

		if serverErr := w.updateFleetServer(recoveryKey, nil); serverErr != nil {
			log.Error().Err(serverErr).Msg("failed to escrow rotated recovery key to Fleet Server, will retry")
			w.pendingRecoveryKey = recoveryKey
			return
		}
		w.encryptionRetryAfter = time.Now().Add(encryptionSuccessBackoff)
		return
	}

	// Only encrypt a volume positively known to be fully decrypted. Anything else (unknown, paused, or a status we do
	// not recognize) is left alone.
	if encryptionStatus.ConversionStatus != bitlocker.ConversionStatusFullyDecrypted {
		log.Info().Msgf("skipping encryption, volume %s is not fully decrypted (conversion status: %d)",
			targetVolume, encryptionStatus.ConversionStatus)
		return
	}

	recoveryKey, encryptionErr := w.performEncryption(targetVolume)
	// before reporting the error to the server, check if the error we've got is valid.
	// see the description of w.isMisreportedDecryptionError and issue #15916.
	var pErr *bitlocker.EncryptionError
	if errors.As(encryptionErr, &pErr) && w.isMisreportedDecryptionError(pErr, encryptionStatus) {
		log.Error().Msg("disk encryption failed due to previous unsuccessful attempt, user action required")
		return
	}
	if encryptionErr == nil {
		w.confirmKeyAfter = time.Time{}
	}

	if serverErr := w.updateFleetServer(recoveryKey, encryptionErr); serverErr != nil {
		log.Error().Err(serverErr).Msg("failed to send encryption result to Fleet Server")
		if encryptionErr == nil && recoveryKey != "" {
			w.pendingRecoveryKey = recoveryKey
		}
		return
	}

	if encryptionErr != nil {
		log.Error().Err(encryptionErr).Msg("failed to encrypt the volume")
		return
	}

	w.pendingRecoveryKey = ""
	w.encryptionRetryAfter = time.Now().Add(encryptionSuccessBackoff)
}

// confirmRecoveryKey sends the server the recovery key that the volume already has. The server requests a refetch if that
// is the key it holds, and stores it if it is not, which happens when the volume was encrypted again outside Fleet. It
// returns false if the volume doesn't have exactly one recovery password, so the key has to be rotated instead. It
// sets confirmKeyAfter, and clears it once the key is sent.
func (w *windowsMDMBitlockerConfigReceiver) confirmRecoveryKey(volume string) bool {
	w.confirmKeyAfter = time.Now()
	password, count, err := w.execGetRecoveryPasswordFn(volume)
	if err == nil && count == 1 && password == "" {
		// The server would replace the key it holds with an empty one.
		err = errors.New("the recovery password is empty")
	}
	if err != nil {
		// Fleet holds a working key, so a failed read is no reason to replace it.
		log.Error().Err(err).Msgf("could not read the recovery key of %s, will retry", volume)
		return true
	}
	if count != 1 {
		log.Info().Msgf("%s has %d recovery passwords instead of one, rotating its recovery key", volume, count)
		return false
	}
	if err := w.updateFleetServer(password, nil); err != nil {
		log.Error().Err(err).Msg("could not send the volume's recovery key to Fleet, will retry")
		return true
	}
	log.Info().Msgf("sent the recovery key that %s already has to Fleet", volume)
	w.confirmKeyAfter = time.Time{}
	w.encryptionRetryAfter = time.Now().Add(encryptionSuccessBackoff)
	return true
}

// ensureBootProtector adds a TPM protector to a volume that nothing can unseal at boot, as a rotation does.
func (w *windowsMDMBitlockerConfigReceiver) ensureBootProtector(volume string) {
	hasProtector, err := w.execHasBootUnsealProtectorFn(volume)
	if err == nil && !hasProtector {
		err = w.execAddTPMProtectorFn(volume)
	}
	if err != nil {
		log.Warn().Err(err).Msgf("could not ensure that %s has a boot protector", volume)
	}
}

// getEncryptionStatusForVolume retrieves the encryption status for a specific volume.
func (w *windowsMDMBitlockerConfigReceiver) getEncryptionStatusForVolume(volume string) (*bitlocker.EncryptionStatus, error) {
	status, err := w.execGetEncryptionStatusFn()
	if err != nil {
		return nil, err
	}

	for _, s := range status {
		if s.DriveVolume == volume {
			if s.Err != nil {
				return nil, s.Err
			}
			return s.Status, nil
		}
	}

	return nil, fmt.Errorf("volume %s not found in enumeration", volume)
}

// performEncryption executes the encryption process.
func (w *windowsMDMBitlockerConfigReceiver) performEncryption(volume string) (string, error) {
	recoveryKey, err := w.execEncryptVolumeFn(volume)
	if err != nil {
		return "", err
	}

	return recoveryKey, nil
}

// isMisreportedDecryptionError checks whether the given error is a potentially
// misreported decryption error.
//
// It addresses cases where a previous encryption attempt failed due to other
// errors but subsequent attempts to encrypt the disk could erroneously return
// a bitlocker.FVE_E_NOT_DECRYPTED error.
//
// This function checks if the disk is actually fully decrypted
// (status.ConversionStatus == bitlocker.CONVERSION_STATUS_FULLY_DECRYPTED) and
// whether the reported error is bitlocker.FVE_E_NOT_DECRYPTED. If these
// conditions are met, the error is not accurately reflecting the disk's actual
// encryption state.
//
// For more context, see issue #15916
func (w *windowsMDMBitlockerConfigReceiver) isMisreportedDecryptionError(err *bitlocker.EncryptionError, status *bitlocker.EncryptionStatus) bool {
	return err.Code() == bitlocker.ErrorCodeNotDecrypted &&
		status != nil &&
		status.ConversionStatus == bitlocker.ConversionStatusFullyDecrypted
}

// reportKeylessError reports a failure that carries no recovery key, but only to a server that will keep the key it
// already holds. An older server overwrites the stored key with the empty value in this payload, which is worse than
// staying silent: the volume is still encrypted, and the admin loses the only key Fleet can show them.
func (w *windowsMDMBitlockerConfigReceiver) reportKeylessError(err error, what string) {
	if !w.EncryptionResult.GetServerCapabilities().Has(fleet.CapabilityWindowsDiskEncryptionErrorKeepsKey) {
		log.Warn().Err(err).Msgf(
			"not reporting %s to Fleet: this server would discard the host's escrowed recovery key", what)
		return
	}
	if serverErr := w.updateFleetServer("", err); serverErr != nil {
		log.Error().Err(serverErr).Msgf("failed to report %s to Fleet Server", what)
	}
}

func (w *windowsMDMBitlockerConfigReceiver) updateFleetServer(key string, err error) error {
	// Getting Bitlocker encryption operation error message if any
	// This is going to be sent to Fleet Server
	bitlockerError := ""
	if err != nil {
		bitlockerError = err.Error()
	}

	// Update Fleet Server with encryption result
	payload := fleet.OrbitHostDiskEncryptionKeyPayload{
		EncryptionKey: []byte(key),
		ClientError:   bitlockerError,
	}

	return w.EncryptionResult.SetOrUpdateDiskEncryptionKey(payload)
}
