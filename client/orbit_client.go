package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/orbit/pkg/logging"
	"github.com/fleetdm/fleet/v4/orbit/pkg/luks"
	"github.com/fleetdm/fleet/v4/orbit/pkg/platform"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/pkg/retry"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/rs/zerolog/log"
)

// OrbitClient exposes the Orbit API to communicate with the Fleet server.
type OrbitClient struct {
	*BaseClient
	nodeKeyFilePath string
	enrollSecret    string
	hostInfo        fleet.OrbitHostInfo

	enrolledMu sync.Mutex
	enrolled   bool

	// reenrollMu guards the 401 debounce state below.
	reenrollMu sync.Mutex
	// unauthenticatedSince is when authenticated requests first started failing with a 401 in the current streak. Zero means the most
	// recent authenticated request succeeded (or none have failed). Used to debounce re-enrollment so a transient/spurious 401 does
	// not throw away an otherwise-valid node key.
	unauthenticatedSince time.Time
	// forceReenroll is armed once 401s have persisted past unauthenticatedReenrollGracePeriod. When set, getNodeKeyOrEnroll
	// re-enrolls (overwriting the existing key).
	forceReenroll bool

	// unsavedNodeKey is a node key the server issued that couldn't be written to disk. Writing it is retried instead of enrolling
	// again, because every enroll rotates the server-side key and is recorded as a new enrollment. Guarded by enrollLock.
	unsavedNodeKey string

	lastRecordedErrMu sync.Mutex
	lastRecordedErr   error

	onGetConfigErrFns           *OnGetConfigErrFuncs
	lastNetErrOnGetConfigLogged time.Time

	lastIdleConnectionsCleanupMu sync.Mutex
	lastIdleConnectionsCleanup   time.Time

	// TestNodeKey is used for testing only.
	TestNodeKey string

	// Interfaces that will receive updated configs
	ConfigReceivers []fleet.OrbitConfigReceiver
	// DefaultConfigPollInterval is how often the config is fetched unless the server nudges this agent on changes,
	// which allows slower fallback polling (see nextConfigInterval). It is also the minimum poll interval and the
	// retry interval after errors.
	DefaultConfigPollInterval time.Duration
	// receiverUpdateContext used by ExecuteConfigReceivers to cancel the update loop.
	receiverUpdateContext context.Context
	// receiverUpdateCancelFunc is used to cancel receiverUpdateContext.
	receiverUpdateCancelFunc context.CancelFunc

	// euaToken is a one-time Fleet-signed JWT from Windows MDM enrollment,
	// sent during orbit enrollment to link the IdP account without prompting.
	euaToken string

	// hostIdentityCertPath is the file path to the host identity certificate issued using SCEP.
	//
	// If set, it is deleted once HTTP 401 errors from Fleet have persisted past unauthenticatedReenrollGracePeriod (see
	// authenticatedRequest), which also causes ExecuteConfigReceivers to terminate and trigger a restart.
	hostIdentityCertPath string

	// ssoWindowSchedules tracks, for each user that logged in, when to re-open the SSO browser window in case they closed it
	// before completing authentication. It starts over when orbit starts or enrolls.
	ssoWindowSchedules map[string]ssoWindowSchedule
	// ssoWindowUser is the last user seen logged in, see SetLoginUserFunc.
	ssoWindowUser string
	// getLoginUser, when set, returns the user the SSO window opens for, or "" if nobody is logged in.
	getLoginUser func() (string, error)

	// openSSOWindow is a function that opens a browser window to the SSO URL.
	openSSOWindow func() error

	// getEntraIDToken, when set, gets an Entra-signed ID token for the logged-in user, which authenticates the end user at
	// enrollment without the browser. See SetEntraIDTokenFunc.
	getEntraIDToken func(fleet.OrbitEntraDeviceTokenRequest) (string, error)
	// entraIDToken is the token to send with the next enroll request. It's only kept while enrolling.
	entraIDToken string
	// entraTokenFailures counts the consecutive tokens that couldn't be obtained or that Fleet rejected, for the backoff.
	entraTokenFailures int

	// refreshEnrollSecret, when set, runs before every enroll attempt. A non-empty result replaces enrollSecret, so a secret
	// delivered while orbit runs is used without a restart.
	refreshEnrollSecret func() string
	// enrollSecretRefreshed records that refreshEnrollSecret replaced enrollSecret since the last successful enroll.
	enrollSecretRefreshed bool

	// onEnrollRejected, when set, runs each time the server rejects the secret an enroll attempt presented.
	onEnrollRejected func()
	// onEndUserAuthRequired, when set, runs each time the server refuses to enroll until the end user authenticates.
	onEndUserAuthRequired func()
	// asksForWindowsZeroTouchHold, when set, reports whether enrollments still ask for a Windows zero-touch hold.
	asksForWindowsZeroTouchHold func() bool

	// refreshCh (size 1) holds a request to fetch the config now instead of at the next tick, see TriggerConfigRefresh.
	refreshCh chan struct{}
	// transportConnected, when set, reports whether the WebSocket transport is connected, see SetTransportConnectedFunc.
	transportConnected func() bool
	// disconnectedCh (size 1) holds a notification that the WebSocket transport disconnected, see TransportDisconnected.
	disconnectedCh chan struct{}
	// connectedCh (size 1) holds a notification that the WebSocket transport connected, see TransportConnected.
	connectedCh chan struct{}

	// fallbackChangesMu protects fallbackChanges.
	fallbackChangesMu sync.Mutex
	// fallbackChanges lists the config fields that a fallback poll found changed, to report to the server on the next
	// config request (fleet.OrbitConfigFallbackChangesHeader).
	fallbackChanges string
}

// FrequentPoller is implemented by config receivers that hold local work retried on config runs (e.g. a result Fleet
// has not accepted yet): while NeedsFrequentPolling returns true, the config keeps being fetched at the default
// interval even when Fleet nudges this agent on changes.
type FrequentPoller interface {
	NeedsFrequentPolling() bool
}

// NotificationQuieter is implemented by config receivers that can tell a notification flag they handle no longer needs the config poll
// as its retry clock (e.g. retrying at that pace has stopped helping), so the flag doesn't keep the config from being fetched at Fleet's
// slower fallback interval.
type NotificationQuieter interface {
	// QuietNotifications clears from n the flags that don't need frequent polling. n is a copy of the fetched notifications.
	QuietNotifications(n *fleet.OrbitConfigNotifications)
}

// Orbit can't tell whether the SSO browser window is still open, so it re-opens it hourly a few times in case the end user
// closed it, then daily, so that tabs don't pile up.
const (
	ssoWindowHourlyInterval = time.Hour
	ssoWindowHourlyReopens  = 3
	ssoWindowDailyInterval  = 24 * time.Hour
)

// ErrSSOWindowNotOpened is what the function set with SetOpenSSOWindowFunc returns when the end user authenticates somewhere
// else for now. It isn't a failure, and the client asks again at the next retry.
var ErrSSOWindowNotOpened = errors.New("sso window not opened")

// unauthenticatedReenrollGracePeriod is how long authenticated requests must keep failing with a 401 before orbit re-enrolls.
// It is a var (not a const) so tests can shorten it.
var unauthenticatedReenrollGracePeriod = 45 * time.Second

func (oc *OrbitClient) SetOpenSSOWindowFunc(f func() error) {
	oc.openSSOWindow = f
}

// SetLoginUserFunc sets a function that returns the logged-in user, so that the SSO window opens right away for each new user,
// such as the end user logging in after an IT admin who prepared the computer.
func (oc *OrbitClient) SetLoginUserFunc(f func() (string, error)) {
	oc.getLoginUser = f
}

var (
	// ErrEntraTokenUnavailable is what the function set with SetEntraIDTokenFunc returns when the host can't get Entra
	// tokens, so the end user signs in with the browser. It's the only case that opens the browser once Fleet asks for a token.
	ErrEntraTokenUnavailable = errors.New("entra ID token unavailable")
	// ErrEntraTokenNoUser is what the function set with SetEntraIDTokenFunc returns when no user is logged in. There is
	// nobody to show the browser to either, so the client asks again at the next retry.
	ErrEntraTokenNoUser = errors.New("no user logged in for entra ID token")
)

// Variables so tests don't wait.
var (
	entraTokenEnrollDelay = time.Second
	// entraTokenRetryDelay is the wait after the first failed token, on top of the enroll retry interval. It doubles with
	// each consecutive failure up to entraTokenMaxRetryDelay, because every attempt is a request to Entra and to Fleet, and
	// a host that keeps failing can do so for as long as it stays unenrolled.
	entraTokenRetryDelay    = 20 * time.Second
	entraTokenMaxRetryDelay = 5 * time.Minute
	entraTokenSleep         = time.Sleep
)

// entraTokenFailed counts a failed token and waits before the next one.
func (oc *OrbitClient) entraTokenFailed() {
	delay := entraTokenMaxRetryDelay
	if oc.entraTokenFailures < 10 {
		delay = min(entraTokenRetryDelay<<oc.entraTokenFailures, entraTokenMaxRetryDelay)
	}
	oc.entraTokenFailures++
	entraTokenSleep(delay)
}

// SetEntraIDTokenFunc sets a function that gets an Entra-signed ID token for the request Fleet sends when the end user must
// authenticate to enroll. The token replaces the browser sign-in.
func (oc *OrbitClient) SetEntraIDTokenFunc(f func(fleet.OrbitEntraDeviceTokenRequest) (string, error)) {
	oc.getEntraIDToken = f
}

// tryEntraIDToken handles an end user authentication required response to an enroll request with an Entra ID token, if Fleet
// asked for one. It returns false when the end user must sign in with the browser, which is only when the host can't get
// Entra tokens at all: a host that can keeps trying, because its end user is expected to authenticate with Entra and not
// with whatever the browser sign-in accepts. Callers must hold enrollLock.
func (oc *OrbitClient) tryEntraIDToken(enrollErr error) bool {
	rejected := oc.entraIDToken != ""
	oc.entraIDToken = ""
	var authErr *EndUserAuthRequiredError
	if oc.getEntraIDToken == nil || !errors.As(enrollErr, &authErr) || authErr.EntraTokenRequest == nil {
		return false
	}
	if rejected {
		log.Info().Int("failures", oc.entraTokenFailures+1).Msg("Fleet did not accept the Entra ID token for end user authentication, retrying")
		oc.entraTokenFailed()
	}
	token, err := oc.getEntraIDToken(*authErr.EntraTokenRequest)
	switch {
	case errors.Is(err, ErrEntraTokenNoUser):
		// Not a failure: the next user to log in gets a prompt first attempt.
		log.Debug().Msg("no user logged in to authenticate with an Entra ID token")
		oc.entraTokenFailures = 0
		entraTokenSleep(entraTokenRetryDelay)
	case errors.Is(err, ErrEntraTokenUnavailable):
		log.Debug().Msg("host can't get Entra ID tokens, end user authenticates via SSO")
		return false
	case err != nil || token == "":
		log.Info().Err(err).Int("failures", oc.entraTokenFailures+1).Msg("get Entra ID token for end user authentication, retrying")
		oc.entraTokenFailed()
	default:
		log.Info().Msg("authenticating end user with an Entra ID token")
		oc.entraIDToken = token
		entraTokenSleep(entraTokenEnrollDelay)
	}
	return true
}

type ssoWindowSchedule struct {
	lastOpen time.Time
	opens    int
}

// due reports whether it's time to open the SSO window.
func (s ssoWindowSchedule) due() bool {
	if s.opens == 0 {
		return true
	}
	interval := ssoWindowHourlyInterval
	if s.opens > ssoWindowHourlyReopens {
		interval = ssoWindowDailyInterval
	}
	elapsed := time.Since(s.lastOpen)
	// A negative time means the clock was set back, so there's no telling how long ago the window was opened.
	return elapsed < 0 || elapsed >= interval
}

// openSSOWindowIfDue opens the SSO window if it's due for the logged-in user. It returns false if that failed.
func (oc *OrbitClient) openSSOWindowIfDue() bool {
	if oc.getLoginUser != nil {
		user, err := oc.getLoginUser()
		if err != nil {
			log.Debug().Err(err).Msg("get logged-in user for SSO window")
		}
		// With nobody logged in, the last user's schedule goes on.
		if user != "" {
			oc.ssoWindowUser = user
		}
	}
	schedule := oc.ssoWindowSchedules[oc.ssoWindowUser]
	if !schedule.due() {
		return true
	}
	if oc.openSSOWindow == nil {
		log.Error().Msg("SSO window open function not set")
		return false
	}
	log.Debug().Msg("opening SSO window")
	switch err := oc.openSSOWindow(); {
	case errors.Is(err, ErrSSOWindowNotOpened):
	case err != nil:
		log.Error().Err(err).Msg("opening SSO window")
		return false
	default:
		// Round strips the monotonic clock, which stops while a Linux host sleeps.
		schedule.lastOpen = time.Now().Round(0)
		schedule.opens++
		if oc.ssoWindowSchedules == nil {
			oc.ssoWindowSchedules = make(map[string]ssoWindowSchedule)
		}
		oc.ssoWindowSchedules[oc.ssoWindowUser] = schedule
	}
	return true
}

// SetEnrollSecretRefresher sets a function consulted before every enroll attempt for a newer enroll secret.
func (oc *OrbitClient) SetEnrollSecretRefresher(f func() string) {
	oc.refreshEnrollSecret = f
}

// SetOnEnrollRejected sets a function called each time the server rejects an enroll attempt's secret.
func (oc *OrbitClient) SetOnEnrollRejected(f func()) {
	oc.onEnrollRejected = f
}

// SetOnEndUserAuthRequired sets a function called each time the server refuses to enroll until the end user authenticates.
func (oc *OrbitClient) SetOnEndUserAuthRequired(f func()) {
	oc.onEndUserAuthRequired = f
}

// SetAsksForWindowsZeroTouchHold sets a function that reports whether a zero-touch host's enrollments still ask Fleet to hold it.
func (oc *OrbitClient) SetAsksForWindowsZeroTouchHold(f func() bool) {
	oc.asksForWindowsZeroTouchHold = f
}

func (oc *OrbitClient) request(verb string, path string, params any, resp any) error {
	ctx := context.Background()
	if _, ok := resp.(BodyHandler); !ok {
		timeoutCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		ctx = timeoutCtx
	}
	return oc.requestWithExternal(ctx, verb, path, params, resp, false)
}

// requestWithExternal is used to make requests to Fleet or external URLs. If external is true, the pathOrURL
// is used as the full URL to make the request to.
func (oc *OrbitClient) requestWithExternal(ctx context.Context, verb string, pathOrURL string, params any, resp any, external bool) error {
	var bodyBytes []byte
	var err error
	if params != nil {
		bodyBytes, err = json.Marshal(params)
		if err != nil {
			return fmt.Errorf("making request json marshalling : %w", err)
		}
	}

	oc.closeIdleConnections()

	if os.Getenv("FLEETD_TEST_HTTPTRACE") == "1" {
		ctx = httptrace.WithClientTrace(ctx, testStdoutHTTPTracer)
	}

	var request *http.Request
	if external {
		request, err = http.NewRequestWithContext(
			ctx,
			verb,
			pathOrURL,
			nil,
		)
		if err != nil {
			return err
		}
	} else {
		parsedURL, err := url.Parse(pathOrURL)
		if err != nil {
			return fmt.Errorf("parsing URL: %w", err)
		}

		requestURL, err := oc.RequestURL(parsedURL.EscapedPath(), parsedURL.RawQuery)
		if err != nil {
			return err
		}
		request, err = http.NewRequestWithContext(
			ctx,
			verb,
			requestURL,
			bytes.NewBuffer(bodyBytes),
		)
		if err != nil {
			return err
		}
		oc.SetClientCapabilitiesHeader(request)
		// Some endpoints authenticate via a request header instead of (or in
		// addition to) the body; let the params set any headers they need.
		if hs, ok := params.(interface{ setRequestHeaders(*http.Request) }); ok {
			hs.setRequestHeaders(request)
		}
	}
	response, err := oc.DoHTTPRequest(request)
	if err != nil {
		oc.setLastRecordedError(err)
		return fmt.Errorf("%s %s: %w", verb, pathOrURL, err)
	}
	defer response.Body.Close()

	if err := oc.ParseResponse(verb, pathOrURL, response, resp); err != nil {
		oc.setLastRecordedError(err)
		return err
	}
	return nil
}

// OnGetConfigErrFuncs defines functions to be executed on GetConfig errors.
type OnGetConfigErrFuncs struct {
	// OnNetErrFunc receives network and 5XX errors on GetConfig requests.
	// These errors are rate limited to once every 5 minutes.
	OnNetErrFunc func(err error)
	// DebugErrFunc receives all errors on GetConfig requests.
	DebugErrFunc func(err error)
}

var (
	netErrInterval            = 5 * time.Minute
	configRetryOnNetworkError = 30 * time.Second
	defaultConfigPollInterval = 30 * time.Second
	// downloadStallTimeout bounds a software-installer download that makes no
	// progress (e.g. a network filter dropping packets mid-transfer). It resets
	// on any received bytes, so slow-but-healthy downloads are unaffected.
	downloadStallTimeout = 60 * time.Second
	// responseHeaderTimeout bounds the wait for response headers, which
	// downloadStallTimeout doesn't cover. Downloads have no request deadline.
	responseHeaderTimeout = 45 * time.Second
)

// NewOrbitClient creates a new OrbitClient.
//
//   - rootDir is the Orbit's root directory, where the Orbit node key is loaded-from/stored.
//   - addr is the address of the Fleet server.
//   - orbitHostInfo is the host system information used for enrolling to Fleet.
//   - onGetConfigErrFns can be used to handle errors in the GetConfig request.
//   - bypassEndUserAuth, when true, omits the end-user auth capability so the server enrolls the
//     host without prompting for end-user authentication (only meaningful on Linux and Windows).
func NewOrbitClient(
	rootDir string,
	addr string,
	rootCA string,
	insecureSkipVerify bool,
	enrollSecret string,
	fleetClientCert *tls.Certificate,
	orbitHostInfo fleet.OrbitHostInfo,
	onGetConfigErrFns *OnGetConfigErrFuncs,
	httpSignerWrapper func(*http.Client) *http.Client,
	hostIdentityCertPath string,
	bypassEndUserAuth bool,
) (*OrbitClient, error) {
	orbitCapabilities := fleet.GetOrbitClientCapabilities()
	if bypassEndUserAuth {
		// Don't advertise the end-user auth capability so the Fleet server enrolls this host without prompting for EUA.
		delete(orbitCapabilities, fleet.CapabilityEndUserAuth)
	}
	bc, err := NewBaseClient(addr, insecureSkipVerify, rootCA, "", fleetClientCert, orbitCapabilities, httpSignerWrapper,
		fleethttp.WithResponseHeaderTimeout(responseHeaderTimeout))
	if err != nil {
		return nil, err
	}

	nodeKeyFilePath := filepath.Join(rootDir, constant.OrbitNodeKeyFileName)
	ctx, cancelFunc := context.WithCancel(context.Background())

	return &OrbitClient{
		nodeKeyFilePath:            nodeKeyFilePath,
		BaseClient:                 bc,
		enrollSecret:               enrollSecret,
		hostInfo:                   orbitHostInfo,
		enrolled:                   false,
		onGetConfigErrFns:          onGetConfigErrFns,
		lastIdleConnectionsCleanup: time.Now(),
		DefaultConfigPollInterval:  defaultConfigPollInterval,
		receiverUpdateContext:      ctx,
		receiverUpdateCancelFunc:   cancelFunc,
		hostIdentityCertPath:       hostIdentityCertPath,
		refreshCh:                  make(chan struct{}, 1),
		disconnectedCh:             make(chan struct{}, 1),
		connectedCh:                make(chan struct{}, 1),
	}, nil
}

// TriggerConfigRefresh asks ExecuteConfigReceivers to fetch the config and run the receivers now, bypassing the config
// cache. Triggers arriving while a run is in progress are merged into a single follow-up run.
func (oc *OrbitClient) TriggerConfigRefresh() {
	select {
	case oc.refreshCh <- struct{}{}:
	default:
	}
}

// TransportConnected tells ExecuteConfigReceivers that the WebSocket transport connected: changes made between the
// last fetch and the server registering the connection were not nudged, so the config is fetched now, if the server
// nudges (its last config had a fallback poll interval) and the last fetch is at least DefaultConfigPollInterval old (a
// flapping connection must not poll faster than without the transport). Non-blocking.
func (oc *OrbitClient) TransportConnected() {
	select {
	case oc.connectedCh <- struct{}{}:
	default:
	}
}

// TransportDisconnected tells ExecuteConfigReceivers that the WebSocket transport disconnected, so changes are no
// longer nudged: a slow fallback poll is shortened to DefaultConfigPollInterval. Non-blocking.
//
// It also drops pooled HTTP connections: a drop often follows sleep or a network change, which leaves them bound
// to a dead local address, so reusing them would stall the next request.
func (oc *OrbitClient) TransportDisconnected() {
	oc.CloseIdleConnections()
	select {
	case oc.disconnectedCh <- struct{}{}:
	default:
	}
}

// SetTransportConnectedFunc sets the function reporting whether the WebSocket transport is connected. While it is,
// and the server sends a fallback poll interval, quiet configs are fetched at that interval instead of
// DefaultConfigPollInterval, as the server nudges this agent on changes (see TriggerConfigRefresh).
func (oc *OrbitClient) SetTransportConnectedFunc(f func() bool) {
	oc.transportConnected = f
}

// SetEUAToken sets a one-time EUA token to include in the enrollment request.
func (oc *OrbitClient) SetEUAToken(token string) {
	oc.euaToken = token
}

// TriggerOrbitRestart triggers a orbit process restart.
func (oc *OrbitClient) TriggerOrbitRestart(reason string) {
	log.Info().Msgf("orbit restart triggered: %s", reason)
	oc.receiverUpdateCancelFunc()
}

// RestartTriggered returns true if any of the config receivers triggered an orbit restart.
func (oc *OrbitClient) RestartTriggered() bool {
	select {
	case <-oc.receiverUpdateContext.Done():
		return true
	default:
		return false
	}
}

// closeIdleConnections attempts to close idle connections from the pool every 55 minutes.
//
// Some load balancers (e.g. AWS ELB) have a maximum lifetime for a connection
// (no matter if the connection is active or not) and will forcefully close the
// connection causing errors in the client (e.g. https://github.com/fleetdm/fleet/issues/18783).
// To prevent these errors, we will attempt to cleanup idle connections every 55
// minutes to not let these connection grow too old. (AWS ELB's default value for maximum
// lifetime of a connection is 3600 seconds.)
func (oc *OrbitClient) closeIdleConnections() {
	oc.lastIdleConnectionsCleanupMu.Lock()
	defer oc.lastIdleConnectionsCleanupMu.Unlock()

	if time.Since(oc.lastIdleConnectionsCleanup) < 55*time.Minute {
		return
	}

	oc.lastIdleConnectionsCleanup = time.Now()
	oc.CloseIdleConnections()
}

func (oc *OrbitClient) RunConfigReceivers() error {
	_, err := oc.runConfigReceivers()
	return err
}

// runConfigReceivers fetches the config, runs the receivers with it and returns it.
func (oc *OrbitClient) runConfigReceivers() (*fleet.OrbitConfig, error) {
	config, err := oc.GetConfig()
	if err != nil {
		return nil, fmt.Errorf("RunConfigReceivers get config: %w", err)
	}

	var errs []error
	var errMu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(len(oc.ConfigReceivers))

	for _, receiver := range oc.ConfigReceivers {
		go func() {
			defer func() {
				if err := recover(); err != nil {
					errMu.Lock()
					errs = append(errs, fmt.Errorf("panic occured in receiver: %v", err))
					errMu.Unlock()
				}
				wg.Done()
			}()

			err := receiver.Run(config)
			if err != nil {
				errMu.Lock()
				errs = append(errs, err)
				errMu.Unlock()
			}
		}()
	}

	wg.Wait()

	if len(errs) != 0 {
		return config, errors.Join(errs...)
	}

	return config, nil
}

func (oc *OrbitClient) RegisterConfigReceiver(cr fleet.OrbitConfigReceiver) {
	oc.ConfigReceivers = append(oc.ConfigReceivers, cr)
}

func (oc *OrbitClient) ExecuteConfigReceivers() error {
	interval := oc.DefaultConfigPollInterval
	timer := time.NewTimer(interval)
	defer timer.Stop()

	var lastConfig *fleet.OrbitConfig
	var lastRun time.Time
	// lastFetchFailed reports whether the last run failed to fetch the config.
	lastFetchFailed := false
	for {
		// The timer firing on the slow interval is the fallback poll: a change it finds was not nudged.
		fallbackPoll := false
		select {
		case <-oc.receiverUpdateContext.Done():
			return nil
		case <-timer.C:
			// interval is only above the default while nudges are trusted.
			fallbackPoll = interval > oc.DefaultConfigPollInterval
		case <-oc.disconnectedCh:
			if interval > oc.DefaultConfigPollInterval {
				interval = oc.DefaultConfigPollInterval
				// Spread out: a server restart disconnects every agent at once.
				timer.Reset(rand.N(interval)) //nolint:gosec // jitter does not need cryptographic randomness
			}
			continue
		case <-oc.connectedCh:
			nudged := lastConfig != nil && lastConfig.WebSocketTransport != nil &&
				lastConfig.WebSocketTransport.OrbitConfigPollInterval != nil
			if !nudged || lastFetchFailed || time.Since(lastRun) < oc.DefaultConfigPollInterval {
				continue
			}
			timer.Stop()
		case <-oc.refreshCh:
			if lastFetchFailed {
				// Fetching the config is failing; leave the retry to the timer.
				continue
			}
			timer.Stop()
		}

		lastRun = time.Now()
		cfg, err := oc.runConfigReceivers()
		lastFetchFailed = cfg == nil
		if cfg != nil {
			if fallbackPoll && lastConfig != nil {
				oc.recordFallbackChanges(lastConfig, cfg)
			}
			lastConfig = cfg
		}
		if err != nil {
			log.Error().Err(err).Msg("running config receivers")
		}
		// After a failed fetch cfg is nil, so the retry is at the default interval.
		if next := oc.nextConfigInterval(cfg); next != interval {
			log.Debug().Str("interval", next.String()).Msg("orbit config poll interval changed")
			interval = next
		}
		timer.Reset(interval)
	}
}

// nextConfigInterval returns how long to wait before polling the config again after a run that fetched cfg: the
// server's fallback interval when the WebSocket transport is connected (so changes are nudged) and nothing is
// pending, otherwise DefaultConfigPollInterval, as many receivers use the poll as their clock while they have work.
func (oc *OrbitClient) nextConfigInterval(cfg *fleet.OrbitConfig) time.Duration {
	if cfg == nil || cfg.WebSocketTransport == nil || cfg.WebSocketTransport.OrbitConfigPollInterval == nil ||
		oc.transportConnected == nil || !oc.transportConnected() {
		return oc.DefaultConfigPollInterval
	}
	notifs := cfg.Notifications
	for _, receiver := range oc.ConfigReceivers {
		if q, ok := receiver.(NotificationQuieter); ok {
			q.QuietNotifications(&notifs)
		}
	}
	if !notifs.IsQuiet() {
		return oc.DefaultConfigPollInterval
	}
	for _, receiver := range oc.ConfigReceivers {
		if p, ok := receiver.(FrequentPoller); ok && p.NeedsFrequentPolling() {
			return oc.DefaultConfigPollInterval
		}
	}
	return max(oc.DefaultConfigPollInterval, time.Duration(*cfg.WebSocketTransport.OrbitConfigPollInterval)*time.Second)
}

// recordFallbackChanges records the fields that differ between prev and cur, to report on the next config request.
func (oc *OrbitClient) recordFallbackChanges(prev, cur *fleet.OrbitConfig) {
	changed := diffJSONFields(prev, cur, "")
	if prevNotifs, curNotifs := prev.Notifications, cur.Notifications; !reflect.DeepEqual(prevNotifs, curNotifs) {
		changed = slices.DeleteFunc(changed, func(f string) bool { return f == "notifications" })
		changed = append(changed, diffJSONFields(prevNotifs, curNotifs, "notifications.")...)
	}
	if len(changed) == 0 {
		return
	}
	log.Debug().Strs("fields", changed).Msg("orbit config change found by fallback poll")

	oc.fallbackChangesMu.Lock()
	defer oc.fallbackChangesMu.Unlock()
	// Merged with any not yet reported.
	fields := slices.Concat(strings.Split(oc.fallbackChanges, ","), changed)
	fields = slices.DeleteFunc(fields, func(f string) bool { return f == "" })
	slices.Sort(fields)
	oc.fallbackChanges = strings.Join(slices.Compact(fields), ",")
}

// diffJSONFields returns the JSON fields (prefixed) whose values differ between a and b.
func diffJSONFields(a, b any, prefix string) []string {
	toFields := func(v any) map[string]json.RawMessage {
		var fields map[string]json.RawMessage
		if raw, err := json.Marshal(v); err == nil {
			_ = json.Unmarshal(raw, &fields)
		}
		return fields
	}
	fa, fb := toFields(a), toFields(b)
	var changed []string
	for name := range fa {
		if _, ok := fb[name]; !ok {
			changed = append(changed, prefix+name)
		}
	}
	for name, vb := range fb {
		if va, ok := fa[name]; !ok || !bytes.Equal(va, vb) {
			changed = append(changed, prefix+name)
		}
	}
	slices.Sort(changed)
	return changed
}

// orbitGetConfigRequest adds the fallback changes header to the config request.
type orbitGetConfigRequest struct {
	fleet.OrbitGetConfigRequest
	fallbackChanges string
}

func (r *orbitGetConfigRequest) setRequestHeaders(req *http.Request) {
	if r.fallbackChanges != "" {
		req.Header.Set(fleet.OrbitConfigFallbackChangesHeader, r.fallbackChanges)
	}
}

func (oc *OrbitClient) InterruptConfigReceivers(err error) {
	oc.receiverUpdateCancelFunc()
}

// GetConfig returns the Orbit config fetched from Fleet server for this instance of OrbitClient.
// On network or 5XX errors the request is retried once before returning the error
// to the caller.
func (oc *OrbitClient) GetConfig() (*fleet.OrbitConfig, error) {
	verb, path := "POST", "/api/fleet/orbit/config"
	var (
		resp fleet.OrbitConfig
		err  error
	)
	oc.fallbackChangesMu.Lock()
	req := &orbitGetConfigRequest{fallbackChanges: oc.fallbackChanges}
	oc.fallbackChanges = ""
	oc.fallbackChangesMu.Unlock()
	// Retry once on transient errors.
	_ = retry.Do(func() error {
		err = oc.authenticatedRequest(verb, path, req, &resp)
		var (
			netErr        net.Error
			statusCodeErr *StatusCodeErr
		)
		if err != nil && oc.onGetConfigErrFns != nil && oc.onGetConfigErrFns.DebugErrFunc != nil {
			oc.onGetConfigErrFns.DebugErrFunc(err)
		}
		if errors.As(err, &netErr) || (errors.As(err, &statusCodeErr) && statusCodeErr.StatusCode() >= 500) {
			now := time.Now()
			if oc.onGetConfigErrFns != nil && oc.onGetConfigErrFns.OnNetErrFunc != nil && now.After(oc.lastNetErrOnGetConfigLogged.Add(netErrInterval)) {
				oc.onGetConfigErrFns.OnNetErrFunc(err)
				oc.lastNetErrOnGetConfigLogged = now
			}
			return err // retry on network or server 5XX errors
		}
		return nil
	}, retry.WithInterval(configRetryOnNetworkError), retry.WithMaxAttempts(2))
	if err != nil && req.fallbackChanges != "" {
		// Not reported; retried with the next request.
		oc.fallbackChangesMu.Lock()
		oc.fallbackChanges = strings.Trim(oc.fallbackChanges+","+req.fallbackChanges, ",")
		oc.fallbackChangesMu.Unlock()
	}
	return &resp, err
}

// SetOrUpdateDeviceToken sends a request to the server to set or update the device token.
func (oc *OrbitClient) SetOrUpdateDeviceToken(deviceAuthToken string) error {
	verb, path := "POST", "/api/fleet/orbit/device_token"
	params := fleet.SetOrUpdateDeviceTokenRequest{
		DeviceAuthToken: deviceAuthToken,
	}
	var resp fleet.SetOrUpdateDeviceTokenResponse
	if err := oc.authenticatedRequest(verb, path, &params, &resp); err != nil {
		return err
	}
	return nil
}

// SetOrUpdateDeviceMappingEmail sends a request to the server to set or update the device mapping email.
func (oc *OrbitClient) SetOrUpdateDeviceMappingEmail(email string) error {
	verb, path := "PUT", "/api/fleet/orbit/device_mapping"
	params := fleet.OrbitPutDeviceMappingRequest{
		Email: email,
	}
	var resp fleet.OrbitPutDeviceMappingResponse
	if err := oc.authenticatedRequest(verb, path, &params, &resp); err != nil {
		return err
	}
	return nil
}

// GetHostScript returns the script fetched from Fleet server to run on this host.
func (oc *OrbitClient) GetHostScript(execID string) (*fleet.HostScriptResult, error) {
	verb, path := "POST", "/api/fleet/orbit/scripts/request"
	var resp fleet.OrbitGetScriptResponse
	if err := oc.authenticatedRequest(verb, path, &fleet.OrbitGetScriptRequest{
		ExecutionID: execID,
	}, &resp); err != nil {
		return nil, err
	}
	return resp.HostScriptResult, nil
}

// SaveHostScriptResult saves the result of running the script on this host.
func (oc *OrbitClient) SaveHostScriptResult(result *fleet.HostScriptResultPayload) error {
	verb, path := "POST", "/api/fleet/orbit/scripts/result"
	var resp fleet.OrbitPostScriptResultResponse
	if err := oc.authenticatedRequest(verb, path, &fleet.OrbitPostScriptResultRequest{
		HostScriptResultPayload: result,
	}, &resp); err != nil {
		return err
	}
	return nil
}

func (oc *OrbitClient) GetInstallerDetails(installId string) (*fleet.SoftwareInstallDetails, error) {
	verb, path := "POST", "/api/fleet/orbit/software_install/details"
	var resp fleet.OrbitGetSoftwareInstallResponse
	if err := oc.authenticatedRequest(verb, path, &fleet.OrbitGetSoftwareInstallRequest{
		InstallUUID: installId,
	}, &resp); err != nil {
		return nil, err
	}
	return resp.SoftwareInstallDetails, nil
}

func (oc *OrbitClient) SaveInstallerResult(payload *fleet.HostSoftwareInstallResultPayload) error {
	verb, path := "POST", "/api/fleet/orbit/software_install/result"
	var resp fleet.OrbitPostSoftwareInstallResultResponse
	if err := oc.authenticatedRequest(verb, path, &fleet.OrbitPostSoftwareInstallResultRequest{
		HostSoftwareInstallResultPayload: payload,
	}, &resp); err != nil {
		return err
	}
	return nil
}

func (oc *OrbitClient) DownloadSoftwareInstaller(installerID uint, downloadDirectory string, progressFunc func(n int)) (string, error) {
	verb, path := "POST", "/api/fleet/orbit/software_install/package?alt=media"
	resp := FileResponse{
		DestPath:     downloadDirectory,
		ProgressFunc: progressFunc,
		StallTimeout: downloadStallTimeout,
	}
	if err := oc.authenticatedRequest(verb, path, &fleet.OrbitDownloadSoftwareInstallerRequest{
		InstallerID: installerID,
	}, &resp); err != nil {
		return "", err
	}
	return resp.GetFilePath(), nil
}

func (oc *OrbitClient) DownloadSoftwareInstallerFromURL(url string, filename string, downloadDirectory string, progressFunc func(int)) (string, error) {
	resp := FileResponse{
		DestPath:      downloadDirectory,
		DestFile:      filename,
		SkipMediaType: true,
		ProgressFunc:  progressFunc,
		StallTimeout:  downloadStallTimeout,
	}
	if err := oc.requestWithExternal(context.Background(), "GET", url, nil, &resp, true); err != nil {
		return "", err
	}
	return resp.GetFilePath(), nil
}

// NullFileResponse discards downloaded file content.
type NullFileResponse struct{}

func (f *NullFileResponse) Handle(resp *http.Response) error {
	_, _, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	if err != nil {
		return fmt.Errorf("parsing media type from response header: %w", err)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	if err != nil {
		return fmt.Errorf("copying from http stream to io.Discard: %w", err)
	}
	return nil
}

// DownloadAndDiscardSoftwareInstaller downloads the software installer and discards it.
// This method is used during load testing by osquery-perf.
func (oc *OrbitClient) DownloadAndDiscardSoftwareInstaller(installerID uint) error {
	verb, path := "POST", "/api/fleet/orbit/software_install/package?alt=media"
	resp := NullFileResponse{}
	return oc.authenticatedRequest(verb, path, &fleet.OrbitDownloadSoftwareInstallerRequest{
		InstallerID: installerID,
	}, &resp)
}

// Ping sends a ping request to the orbit/ping endpoint.
func (oc *OrbitClient) Ping() error {
	verb, path := "HEAD", "/api/fleet/orbit/ping"
	err := oc.request(verb, path, nil, nil)
	if err == nil || IsNotFoundErr(err) {
		// notFound is ok, it means an old server without the capabilities header
		return nil
	}
	return err
}

func (oc *OrbitClient) enroll() (string, error) {
	// Callers hold enrollLock, which is what makes updating enrollSecret here safe.
	if oc.refreshEnrollSecret != nil {
		if secret := oc.refreshEnrollSecret(); secret != "" && secret != oc.enrollSecret {
			oc.enrollSecret = secret
			oc.enrollSecretRefreshed = true
		}
	}

	verb, path := "POST", "/api/fleet/orbit/enroll"
	params := fleet.EnrollOrbitRequest{
		EnrollSecret:               oc.enrollSecret,
		HardwareUUID:               oc.hostInfo.HardwareUUID,
		HardwareSerial:             oc.hostInfo.HardwareSerial,
		Hostname:                   oc.hostInfo.Hostname,
		Platform:                   oc.hostInfo.Platform,
		PlatformLike:               oc.hostInfo.PlatformLike,
		OsqueryIdentifier:          oc.hostInfo.OsqueryIdentifier,
		ComputerName:               oc.hostInfo.ComputerName,
		HardwareModel:              oc.hostInfo.HardwareModel,
		EUAToken:                   oc.euaToken,
		EntraIDToken:               oc.entraIDToken,
		AutopilotDeviceID:          oc.hostInfo.AutopilotDeviceID,
		WindowsZeroTouch:           oc.hostInfo.WindowsZeroTouch,
		WindowsZeroTouchInstallKey: oc.hostInfo.WindowsZeroTouchInstallKey,
	}
	if oc.asksForWindowsZeroTouchHold != nil && !oc.asksForWindowsZeroTouchHold() {
		params.WindowsZeroTouch = false
	}
	var resp fleet.EnrollOrbitResponse
	err := oc.request(verb, path, params, &resp)
	if err != nil {
		return "", err
	}
	return resp.OrbitNodeKey, nil
}

// enrollLock helps protect the enrolling process in case mutliple OrbitClients
// want to re-enroll at the same time.
var enrollLock sync.Mutex

// getNodeKeyOrEnroll attempts to read the orbit node key if the file exists on disk
// otherwise it enrolls the host with Fleet and saves the node key to disk
func (oc *OrbitClient) getNodeKeyOrEnroll() (string, error) {
	if oc.TestNodeKey != "" {
		return oc.TestNodeKey, nil
	}

	enrollLock.Lock()
	defer enrollLock.Unlock()

	orbitNodeKey, err := os.ReadFile(oc.nodeKeyFilePath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("read orbit node key file: %w", err)
	}
	// A present, non-empty key is reused unless the server has been rejecting it (forceReenroll). Read it once so the reuse check and
	// the log message below agree even if a concurrent 401 flips it.
	forced := oc.reenrollForced()
	if err == nil && len(bytes.TrimSpace(orbitNodeKey)) > 0 && !forced && oc.unsavedNodeKey == "" {
		return string(orbitNodeKey), nil
	}

	switch {
	case oc.unsavedNodeKey != "":
		// The server already rotated the key, so the one on disk (if any) is stale.
		log.Info().Str("server", oc.BaseURL.String()).Msg("retrying write of orbit node key from a previous enroll")
	case forced:
		// The node key on disk was repeatedly rejected with a 401; re-enroll to obtain a fresh one.
		log.Info().Str("server", oc.BaseURL.String()).Msg("orbit node key was rejected by the server, re-enrolling")
	case err == nil:
		// The file exists but is empty (e.g. a prior write was interrupted). Enroll instead of
		// sending an empty key that the server would reject with a 401.
		log.Info().Str("server", oc.BaseURL.String()).Msg("orbit node key file is empty, enrolling")
	default:
		log.Info().Str("server", oc.BaseURL.String()).Msg("orbit node key file not found, enrolling")
	}

	// The Entra ID token is a credential of the end user, so it isn't kept once enrolling ends, however it ends.
	defer func() {
		oc.entraIDToken = ""
		oc.entraTokenFailures = 0
	}()

	var orbitNodeKey_ string
	if err := retry.Do(
		func() error {
			orbitNodeKey_, err = oc.enrollAndWriteNodeKeyFile()
			return err
		},
		// The below configuration means the following retry intervals (exponential backoff):
		// 10s, 20s, 40s, 80s, 160s and then return the failure (max attempts = 6)
		// thus executing no more than ~6 enroll request failures every ~5 minutes.
		retry.WithInterval(orbitEnrollRetryInterval()),
		retry.WithMaxAttempts(constant.OrbitEnrollMaxRetries),
		retry.WithBackoffMultiplier(constant.OrbitEnrollBackoffMultiplier),
		retry.WithErrorFilter(func(err error) (errorOutcome retry.ErrorOutcome) {
			log.Info().Err(err).Msg("orbit enroll attempt failed")
			switch {
			case IsNotFoundErr(err):
				// Do not retry if the endpoint does not exist.
				return retry.ErrorOutcomeDoNotRetry
			case errors.Is(err, errNodeKeyDirMissing):
				// Retrying won't recreate the directory; only a reinstall does.
				return retry.ErrorOutcomeDoNotRetry
			case errors.Is(err, ErrEndUserAuthRequired):
				// If we get an ErrEndUserAuthRequired error, then the user
				// needs to authenticate with the identity provider.
				//
				// Open a browser window to the sign-on page and
				// then keep retrying until they authenticate.
				log.Debug().Msg("enroll unauthenticated, waiting for end-user to authenticate via SSO")
				if oc.onEndUserAuthRequired != nil {
					oc.onEndUserAuthRequired()
				}
				if oc.tryEntraIDToken(err) {
					return retry.ErrorOutcomeResetAttempts
				}
				if !oc.openSSOWindowIfDue() {
					return retry.ErrorOutcomeNormalRetry
				}
				// Sleep for 20 seconds, making the total retry interval 30 seconds
				time.Sleep(20 * time.Second)
				return retry.ErrorOutcomeResetAttempts
			default:
				if errors.Is(err, ErrUnauthenticated) && oc.onEnrollRejected != nil {
					oc.onEnrollRejected()
				}
				logging.LogErrIfEnvNotSet(constant.SilenceEnrollLogErrorEnvVar, err, "enroll failed, retrying")
				return retry.ErrorOutcomeNormalRetry
			}
		}),
	); err != nil {
		if IsNotFoundErr(err) {
			return "", errors.New("enroll endpoint does not exist")
		}
		if errors.Is(err, errNodeKeyDirMissing) {
			// Orbit can't work without its root dir. Once it exits, the service manager usually can't relaunch it (the binary lived under
			// that dir) until fleetd is reinstalled.
			if oc.receiverUpdateCancelFunc != nil {
				log.Info().Err(err).Msg("orbit root directory is gone, exiting")
				oc.receiverUpdateCancelFunc()
			}
			return "", err
		}
		return "", fmt.Errorf("orbit node key enroll failed, attempts=%d", constant.OrbitEnrollMaxRetries)
	}
	// Enrollment succeeded and the new key has been written, so clear any armed re-enroll / 401 streak.
	oc.clearReenrollState()
	oc.ssoWindowSchedules = nil
	// osquery was started with the enroll secret orbit held then, so it would keep re-enrolling with the old one. Restarting hands
	// it the new secret, and only now is that safe: the node key on disk is valid, so the restarted orbit does not need to enroll.
	if oc.enrollSecretRefreshed {
		oc.enrollSecretRefreshed = false
		if oc.receiverUpdateCancelFunc != nil {
			log.Info().Msg("enrolled with a newly delivered enroll secret, restarting so osquery uses it")
			oc.receiverUpdateCancelFunc()
		}
	}
	return orbitNodeKey_, nil
}

// GetNodeKey gets the orbit node key from file.
func (oc *OrbitClient) GetNodeKey() (string, error) {
	orbitNodeKey, err := os.ReadFile(oc.nodeKeyFilePath)
	if err != nil {
		return "", err
	}
	return string(orbitNodeKey), nil
}

// errNodeKeyDirMissing is returned instead of enrolling when the node key's directory is gone (e.g. the root dir was removed while
// orbit runs): the key couldn't be saved, so the enroll would only rotate the server-side key.
var errNodeKeyDirMissing = errors.New("orbit node key directory does not exist")

// enrollAndWriteNodeKeyFile enrolls and saves the new node key. If a previous call enrolled but failed to save the key, it retries
// saving that key without enrolling again. Callers must hold enrollLock.
func (oc *OrbitClient) enrollAndWriteNodeKeyFile() (string, error) {
	dir := filepath.Dir(oc.nodeKeyFilePath)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: %s", errNodeKeyDirMissing, dir)
	}

	orbitNodeKey := oc.unsavedNodeKey
	if orbitNodeKey == "" {
		var err error
		orbitNodeKey, err = oc.enroll()
		if err != nil {
			return "", fmt.Errorf("enroll request: %w", err)
		}
	}
	if err := oc.writeNodeKeyFile(orbitNodeKey); err != nil {
		oc.unsavedNodeKey = orbitNodeKey
		return "", err
	}
	oc.unsavedNodeKey = ""
	return orbitNodeKey, nil
}

func (oc *OrbitClient) writeNodeKeyFile(orbitNodeKey string) error {
	// Write the new node key atomically: write+restrict a temp file in the same directory, then rename it over the destination. This
	// guarantees we never truncate or remove an existing, still-valid node key until the new key is fully on disk, so a crash
	// mid-write (or an enroll that is ultimately rejected) cannot leave the host with an empty or missing node key file.
	tmp, err := os.CreateTemp(filepath.Dir(oc.nodeKeyFilePath), ".orbit-node-key-*")
	if err != nil {
		return fmt.Errorf("create temp orbit node key file: %w", err)
	}
	tmpPath := tmp.Name()
	renamed := false
	closed := false
	closeTmp := func() error {
		if closed {
			return nil
		}
		closed = true
		return tmp.Close()
	}
	defer func() {
		if !renamed {
			_ = closeTmp()
			_ = os.Remove(tmpPath)
		}
	}()

	if runtime.GOOS == "windows" {
		// Restrict file access before the key material is written so the secret is never on disk
		// with default (inherited) permissions.
		if err := platform.ChmodRestrictFile(tmpPath); err != nil {
			return fmt.Errorf("apply ACLs: %w", err)
		}
	}
	if _, err := tmp.WriteString(orbitNodeKey); err != nil {
		return fmt.Errorf("write temp orbit node key file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync temp orbit node key file: %w", err)
	}
	if err := closeTmp(); err != nil {
		return fmt.Errorf("close temp orbit node key file: %w", err)
	}
	// os.Rename atomically replaces the destination; this matches orbit's existing atomic-write pattern (e.g. pkg/update). On Windows
	// a rename can fail with a sharing violation if another process (e.g. antivirus/EDR) holds the destination open at this instant
	// (orbit already contends with Windows file-in-use locking elsewhere, see orbit/pkg/platform). On failure we don't leave an empty
	// or partial file: the prior key stays on disk. That key is stale (the server already rotated it), so the caller keeps the new
	// key in unsavedNodeKey and retries this write instead of using it.
	if err := os.Rename(tmpPath, oc.nodeKeyFilePath); err != nil {
		return fmt.Errorf("replace orbit node key file: %w", err)
	}
	renamed = true

	return nil
}

func (oc *OrbitClient) authenticatedRequest(verb string, path string, params any, resp any) error {
	nodeKey, err := oc.getNodeKeyOrEnroll()
	if err != nil {
		return err
	}

	s := params.(fleet.SetOrbitNodeKeyer)
	s.SetOrbitNodeKey(nodeKey)

	err = oc.request(verb, path, params, resp)
	switch {
	case err == nil:
		oc.setEnrolled(true)
		// A successful authenticated request means the node key is valid; clear any 401 streak.
		oc.clearReenrollState()
		return nil
	case errors.Is(err, ErrUnauthenticated):
		// A 401 on an authenticated request means the server rejected the orbit node key. Rather than reacting to a single 401, we wait until 401s have persisted for unauthenticatedReenrollGracePeriod.
		oc.setEnrolled(false)
		reenroll, waited := oc.noteUnauthenticated()
		if reenroll {
			log.Info().Str("path", path).Str("after", waited.Round(time.Second).String()).
				Msg("orbit node key repeatedly rejected with 401, will re-enroll on next request")
		} else {
			log.Info().Str("path", path).Str("after", waited.Round(time.Second).String()).
				Msg("orbit received 401 unauthenticated, retrying with existing node key before re-enrolling")
			return err
		}

		if oc.hostIdentityCertPath != "" {
			if err := os.Remove(oc.hostIdentityCertPath); err != nil {
				log.Info().Err(err).Msg("remove orbit host identity cert")
			}
			log.Info().Msg("removed orbit host identity cert, triggering a restart")
			oc.receiverUpdateCancelFunc()
		}
		return err
	default:
		return err
	}
}

// noteUnauthenticated records a 401 on an authenticated request and reports whether 401s have persisted long enough
// (unauthenticatedReenrollGracePeriod) to warrant a re-enroll, along with how long the current 401 streak has lasted. When it
// returns true it arms forceReenroll, which getNodeKeyOrEnroll acts on (overwriting the existing key) on the next call.
func (oc *OrbitClient) noteUnauthenticated() (reenroll bool, waited time.Duration) {
	oc.reenrollMu.Lock()
	defer oc.reenrollMu.Unlock()
	now := time.Now()
	if oc.unauthenticatedSince.IsZero() {
		oc.unauthenticatedSince = now
	}
	waited = now.Sub(oc.unauthenticatedSince)
	if waited >= unauthenticatedReenrollGracePeriod {
		oc.forceReenroll = true
		return true, waited
	}
	return false, waited
}

// reenrollForced reports whether a re-enroll has been armed by repeated 401s.
func (oc *OrbitClient) reenrollForced() bool {
	oc.reenrollMu.Lock()
	defer oc.reenrollMu.Unlock()
	return oc.forceReenroll
}

// clearReenrollState resets the 401 streak and any armed re-enroll, called after a successful
// authenticated request or a successful (re-)enroll.
func (oc *OrbitClient) clearReenrollState() {
	oc.reenrollMu.Lock()
	defer oc.reenrollMu.Unlock()
	oc.unauthenticatedSince = time.Time{}
	oc.forceReenroll = false
}

func (oc *OrbitClient) Enrolled() bool {
	oc.enrolledMu.Lock()
	defer oc.enrolledMu.Unlock()
	return oc.enrolled
}

func (oc *OrbitClient) setEnrolled(v bool) {
	oc.enrolledMu.Lock()
	defer oc.enrolledMu.Unlock()
	oc.enrolled = v
}

func (oc *OrbitClient) LastRecordedError() error {
	oc.lastRecordedErrMu.Lock()
	defer oc.lastRecordedErrMu.Unlock()
	return oc.lastRecordedErr
}

func (oc *OrbitClient) setLastRecordedError(err error) {
	oc.lastRecordedErrMu.Lock()
	defer oc.lastRecordedErrMu.Unlock()
	oc.lastRecordedErr = fmt.Errorf("%s: %w", time.Now().UTC().Format("2006-01-02T15:04:05Z"), err)
}

func orbitEnrollRetryInterval() time.Duration {
	interval := os.Getenv("FLEETD_ENROLL_RETRY_INTERVAL")
	if interval != "" {
		d, err := time.ParseDuration(interval)
		if err == nil {
			return d
		}
	}
	return constant.OrbitEnrollRetrySleep
}

// SetOrUpdateDiskEncryptionKey sends a request to the server to set or update the disk encryption keys.
func (oc *OrbitClient) SetOrUpdateDiskEncryptionKey(diskEncryptionStatus fleet.OrbitHostDiskEncryptionKeyPayload) error {
	verb, path := "POST", "/api/fleet/orbit/disk_encryption_key"
	var resp fleet.OrbitPostDiskEncryptionKeyResponse
	if err := oc.authenticatedRequest(verb, path, &fleet.OrbitPostDiskEncryptionKeyRequest{
		EncryptionKey: diskEncryptionStatus.EncryptionKey,
		ClientError:   diskEncryptionStatus.ClientError,
	}, &resp); err != nil {
		return err
	}
	return nil
}

// SetOrUpdateDiskEncryptionProtection reports what the agent did about a volume that was encrypted but unprotected.
func (oc *OrbitClient) SetOrUpdateDiskEncryptionProtection(outcome fleet.DiskEncryptionProtectionOutcome, clientError string) error {
	verb, path := "POST", "/api/fleet/orbit/disk_encryption_protection"
	var resp fleet.OrbitPostDiskEncryptionProtectionResponse
	return oc.authenticatedRequest(verb, path, &fleet.OrbitPostDiskEncryptionProtectionRequest{
		Outcome:     outcome,
		ClientError: clientError,
	}, &resp)
}

// GetDiskEncryptionPINDetails collects the BitLocker startup PIN the end user submitted. The server hands it out only
// once, so the caller must be ready to apply it. A 404 means there is nothing to apply.
func (oc *OrbitClient) GetDiskEncryptionPINDetails() (pin, requestUUID string, err error) {
	verb, path := "POST", "/api/fleet/orbit/disk_encryption_pin/details"
	var resp fleet.OrbitGetDiskEncryptionPINDetailsResponse
	if err := oc.authenticatedRequest(verb, path, &fleet.OrbitGetDiskEncryptionPINDetailsRequest{}, &resp); err != nil {
		return "", "", err
	}
	return resp.PIN, resp.RequestUUID, nil
}

// SetDiskEncryptionPINResult reports whether the PIN collected with requestUUID was applied. A 404 means the server no longer wants this outcome.
func (oc *OrbitClient) SetDiskEncryptionPINResult(requestUUID string, outcome fleet.BitLockerPINRequestStatus, clientError string) error {
	verb, path := "POST", "/api/fleet/orbit/disk_encryption_pin/result"
	var resp fleet.OrbitPostDiskEncryptionPINResultResponse
	return oc.authenticatedRequest(verb, path, &fleet.OrbitPostDiskEncryptionPINResultRequest{
		RequestUUID: requestUUID,
		Outcome:     outcome,
		ClientError: clientError,
	}, &resp)
}

const httpTraceTimeFormat = "2006-01-02T15:04:05Z"

var testStdoutHTTPTracer = &httptrace.ClientTrace{
	ConnectStart: func(network, addr string) {
		fmt.Printf(
			"httptrace: %s: ConnectStart: %s, %s\n",
			time.Now().UTC().Format(httpTraceTimeFormat), network, addr,
		)
	},
	ConnectDone: func(network, addr string, err error) {
		fmt.Printf(
			"httptrace: %s: ConnectDone: %s, %s, err='%s'\n",
			time.Now().UTC().Format(httpTraceTimeFormat), network, addr, err,
		)
	},
}

// GetSetupExperienceStatus checks the status of the setup experience for this host.
func (oc *OrbitClient) GetSetupExperienceStatus(resetFailedSetupSteps bool) (*fleet.SetupExperienceStatusPayload, error) {
	verb, path := "POST", "/api/fleet/orbit/setup_experience/status"
	var resp fleet.GetOrbitSetupExperienceStatusResponse
	err := oc.authenticatedRequest(verb, path, &fleet.GetOrbitSetupExperienceStatusRequest{
		ResetFailedSetupSteps: resetFailedSetupSteps,
	}, &resp)
	if err != nil {
		return nil, err
	}
	return resp.Results, nil
}

func (oc *OrbitClient) SendLinuxKeyEscrowResponse(lr luks.LuksResponse) error {
	verb, path := "POST", "/api/fleet/orbit/luks_data"
	var resp fleet.OrbitPostLUKSResponse
	if err := oc.authenticatedRequest(verb, path, &fleet.OrbitPostLUKSRequest{
		Passphrase:  lr.Passphrase,
		KeySlot:     lr.KeySlot,
		Salt:        lr.Salt,
		ClientError: lr.Err,
		KeyType:     lr.KeyType,
	}, &resp); err != nil {
		return err
	}
	return nil
}

// SendEntraDeviceToken reports the Entra ID token that proves the host's Entra device ID.
func (oc *OrbitClient) SendEntraDeviceToken(idToken string) error {
	verb, path := "POST", "/api/fleet/orbit/entra_device_token"
	var resp fleet.OrbitPostEntraDeviceTokenResponse
	return oc.authenticatedRequest(verb, path, &fleet.OrbitPostEntraDeviceTokenRequest{IDToken: idToken}, &resp)
}

// SendLinuxKeyEscrowStatus reports progress on a LUKS escrow request.
func (oc *OrbitClient) SendLinuxKeyEscrowStatus(status string) error {
	verb, path := "POST", "/api/fleet/orbit/luks_data"
	var resp fleet.OrbitPostLUKSResponse
	return oc.authenticatedRequest(verb, path, &fleet.OrbitPostLUKSRequest{Status: status}, &resp)
}

// SendManagedLocalAccountPassword escrows the password of the managed local admin account that fleetd created on this
// Windows host. A non-empty clientError reports that creating the account failed, which the server records against the
// host and which makes it ask this host to try again.
func (oc *OrbitClient) SendManagedLocalAccountPassword(password, clientError string) error {
	verb, path := "POST", "/api/fleet/orbit/managed_local_account"
	var resp fleet.OrbitPostManagedLocalAccountResponse
	if err := oc.authenticatedRequest(verb, path, &fleet.OrbitPostManagedLocalAccountRequest{
		Password:    password,
		ClientError: clientError,
	}, &resp); err != nil {
		return err
	}
	return nil
}

// ReportWindowsMDMEnrollmentAccount tells Fleet which account fleetd moved this host's Windows MDM enrollment to.
func (oc *OrbitClient) ReportWindowsMDMEnrollmentAccount(accountSID string) error {
	verb, path := "POST", "/api/fleet/orbit/windows_mdm/enrollment_account"
	var resp fleet.OrbitPostWindowsMDMEnrollmentAccountResponse
	return oc.authenticatedRequest(verb, path, &fleet.OrbitPostWindowsMDMEnrollmentAccountRequest{AccountSID: accountSID}, &resp)
}

// ReportWindowsZeroTouchResult tells Fleet how Windows zero-touch setup ended on this host.
func (oc *OrbitClient) ReportWindowsZeroTouchResult(status fleet.WindowsZeroTouchStatus) error {
	verb, path := "POST", "/api/fleet/orbit/windows_zero_touch/result"
	var resp fleet.OrbitPostWindowsZeroTouchResultResponse
	return oc.authenticatedRequest(verb, path, &fleet.OrbitPostWindowsZeroTouchResultRequest{Status: status}, &resp)
}

func (oc *OrbitClient) InitiateSetupExperience() (fleet.SetupExperienceInitResult, error) {
	verb, path := "POST", "/api/fleet/orbit/setup_experience/init"
	var resp fleet.OrbitSetupExperienceInitResponse
	if err := oc.authenticatedRequest(verb, path, &fleet.OrbitSetupExperienceInitRequest{}, &resp); err != nil {
		return fleet.SetupExperienceInitResult{}, err
	}
	return resp.Result, nil
}
