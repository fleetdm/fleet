package main

import (
	"crypto/tls"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/gorilla/websocket"
)

// Tunables mirror orbit's wstransport manager defaults (see
// orbit/pkg/wstransport.Options.applyDefaults), so load tests exercise the
// same connect/reconnect behavior as real fleetd.
const (
	wsNotificationsPath  = "/api/fleet/orbit/notifications"
	wsReconnectJitterMax = 30 * time.Second
	wsBackoffBase        = 5 * time.Second
	wsBackoffCap         = 5 * time.Minute
	wsServerPingInterval = 5 * time.Minute
	wsHandshakeTimeout   = 30 * time.Second
)

// wsOfflineCheckInterval is how often a connected transport checks whether its host went offline.
var wsOfflineCheckInterval = time.Minute

// wsTransport simulates orbit's WebSocket notification transport
// (orbit/pkg/wstransport.Manager): one distributed read+write cycle per
// "check now" notification, coalescing triggers arriving mid-cycle into a
// single queued follow-up. The simulator runs the whole iteration inline (no
// separate osquery process), so orbit's three iteration states collapse into
// one busy flag with the same external behavior: at most one cycle in flight,
// at most one queued.
type wsTransport struct {
	agent *agent

	// connected is true while the WebSocket is up; the agent's distributed
	// poll ticks are skipped while it is set (see agent.wsPollTick).
	connected atomic.Bool

	// mu guards the iteration state: busy while a read+write cycle runs,
	// pending when a trigger arrived mid-cycle.
	mu      sync.Mutex
	busy    bool
	pending bool

	done     chan struct{}
	stopOnce sync.Once
}

func newWSTransport(a *agent) *wsTransport {
	return &wsTransport{agent: a, done: make(chan struct{})}
}

func (w *wsTransport) stop() {
	w.stopOnce.Do(func() { close(w.done) })
}

func (w *wsTransport) stopped() bool {
	select {
	case <-w.done:
		return true
	default:
		return false
	}
}

// run dials, services and re-dials the WebSocket until stopped, mirroring
// orbit's connection loop: backoff on failed dials, jitter before re-dials so
// a server restart doesn't produce a thundering herd.
func (w *wsTransport) run() {
	backoff := wsBackoffBase
	for {
		if w.stopped() || !w.waitOnline() {
			return
		}
		conn, err := w.dial()
		if err != nil {
			w.agent.stats.IncrementWebSocketErrors()
			if !w.sleep(backoff) {
				return
			}
			backoff = min(backoff*2, wsBackoffCap)
			continue
		}
		backoff = wsBackoffBase
		w.agent.stats.IncrementWebSocketConnects()
		w.agent.stats.UpdateWebSocketConnected(1)
		w.connected.Store(true)
		// Like orbit, fetch the orbit config on connect: changes made before
		// the server registered the connection were never notified.
		w.agent.orbitConfigTransportConnected()
		w.readLoop(conn)
		w.connected.Store(false)
		w.agent.stats.UpdateWebSocketConnected(-1)
		select {
		case w.agent.orbitConfigDisconnected <- struct{}{}:
		default:
		}
		_ = conn.Close()
		if w.stopped() {
			return
		}
		if !w.sleep(time.Duration(rand.Int64N(int64(wsReconnectJitterMax)))) { //nolint:gosec // jitter does not need cryptographic randomness
			return
		}
	}
}

// readLoop consumes notifications until the connection breaks or the
// transport is stopped. As in orbit, the read deadline doubles as connection
// liveness: the server pings every wsServerPingInterval and every ping
// refreshes the deadline.
func (w *wsTransport) readLoop(conn *websocket.Conn) {
	// Unblock the blocking read when the transport is stopped.
	stop := make(chan struct{})
	defer close(stop)
	// An offline host (--stale_prob, --online_fraction) holds no connection either.
	go func() {
		offline := time.NewTicker(wsOfflineCheckInterval)
		defer offline.Stop()
		for {
			select {
			case <-w.done:
				_ = conn.Close()
				return
			case <-stop:
				return
			case <-offline.C:
				if !w.agent.online(time.Now()) {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	deadline := 2 * wsServerPingInterval
	_ = conn.SetReadDeadline(time.Now().Add(deadline))
	defaultPingHandler := conn.PingHandler()
	conn.SetPingHandler(func(message string) error {
		_ = conn.SetReadDeadline(time.Now().Add(deadline))
		return defaultPingHandler(message)
	})

	for {
		var msg fleet.AgentWSMessage
		if err := conn.ReadJSON(&msg); err != nil {
			// A stopped transport closes the connection itself; the resulting
			// read error is not worth logging.
			if !w.stopped() && w.agent.online(time.Now()) {
				log.Printf("agent %d: websocket read failed: %s", w.agent.agentIndex, err)
			}
			return
		}
		// Unknown notification types are ignored for forward compatibility,
		// like orbit.
		switch msg.Type {
		case fleet.AgentWSMessageTypeDistributedRead:
			w.agent.stats.IncrementWebSocketNotifications()
			w.trigger()
		case fleet.AgentWSMessageTypeOrbitConfig:
			w.agent.stats.IncrementWebSocketNotifications()
			w.agent.requestOrbitConfig()
		case fleet.AgentWSMessageTypeOsqueryConfig:
			w.agent.stats.IncrementWebSocketNotifications()
			if w.agent.osqueryConfigViaOrbit() {
				select {
				case w.agent.osqueryConfigNudge <- struct{}{}:
				default:
				}
			}
		case fleet.AgentWSMessageTypeDesktop:
			w.agent.stats.IncrementWebSocketNotifications()
			w.agent.desktopGeneration.Add(1)
		}
	}
}

// trigger starts one distributed read+write cycle, or queues one if a cycle
// is already in flight. It is the single entry point for notifications and
// poll ticks, coalescing them under the same rule as orbit's Manager.trigger:
// at most one cycle in flight, at most one follow-up queued.
func (w *wsTransport) trigger() {
	if !w.agent.online(time.Now()) {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.busy {
		w.pending = true
		return
	}
	w.busy = true
	go w.runCycle()
}

// runCycle performs distributed read+write cycles until none is queued. A
// failed read drops the queued trigger, like orbit: retrying immediately
// would tight-loop against a failing server, and the server's per-tick
// re-notify (or the polling fallback) re-triggers while work remains due.
// So does a host that went offline during the cycle.
func (w *wsTransport) runCycle() {
	for {
		resp, err := w.agent.DistributedRead()
		if err == nil && len(resp.Queries) > 0 {
			_ = w.agent.DistributedWrite(resp.Queries)
		}
		w.mu.Lock()
		fire := w.pending && err == nil && !w.stopped() && w.agent.online(time.Now())
		w.pending = false
		if !fire {
			w.busy = false
			w.mu.Unlock()
			return
		}
		w.mu.Unlock()
	}
}

// dial performs the authenticated WebSocket upgrade with the orbit node key,
// like orbit.
func (w *wsTransport) dial() (*websocket.Conn, error) {
	wsURL, err := url.Parse(w.agent.serverAddress)
	if err != nil {
		return nil, err
	}
	switch wsURL.Scheme {
	case "https":
		wsURL.Scheme = "wss"
	case "http":
		wsURL.Scheme = "ws"
	}
	wsURL.Path = wsNotificationsPath

	dialer := &websocket.Dialer{
		Proxy:            http.ProxyFromEnvironment,
		HandshakeTimeout: wsHandshakeTimeout,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, // nolint:gosec // load-test tool, matches the simulator's HTTP client
		},
	}
	header := http.Header{}
	header.Set("Authorization", "Node key "+*w.agent.orbitNodeKey)

	conn, resp, err := dialer.Dial(wsURL.String(), header)
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	return conn, err
}

// sleep waits for d or until stopped; it reports false when stopped.
// waitOnline blocks while the host is offline, and reports false if the transport is stopped
// meanwhile.
func (w *wsTransport) waitOnline() bool {
	for !w.agent.online(time.Now()) {
		if !w.sleep(wsOfflineCheckInterval) {
			return false
		}
	}
	return true
}

func (w *wsTransport) sleep(d time.Duration) bool {
	if d <= 0 {
		return !w.stopped()
	}
	select {
	case <-time.After(d):
		return true
	case <-w.done:
		return false
	}
}

// syncWSTransport starts or stops the simulated WebSocket transport to match
// the server's orbit config directive. Real fleetd restarts itself when the
// directive flips (see orbit/pkg/wstransport.ToggleReceiver); the simulator
// just starts or stops the loop.
func (a *agent) syncWSTransport(directive *fleet.OrbitWebSocketTransportConfig) {
	enabled := a.wsSupported && directive != nil && directive.Enabled
	// Real fleetd restarts to switch osquery's config plugin; the simulator
	// switches in place.
	var osqueryConfigPollInterval int64
	if enabled && directive.OsqueryConfigPollInterval != nil && a.orbitNodeKey != nil {
		osqueryConfigPollInterval = int64(*directive.OsqueryConfigPollInterval)
	}
	a.osqueryConfigPollInterval.Store(osqueryConfigPollInterval)
	var desktopPollInterval int64
	if enabled && directive.DesktopPollInterval != nil {
		desktopPollInterval = int64(*directive.DesktopPollInterval)
	}
	a.desktopPollInterval.Store(desktopPollInterval)
	a.wsMu.Lock()
	defer a.wsMu.Unlock()
	switch {
	case enabled && a.ws == nil:
		a.ws = newWSTransport(a)
		go a.ws.run()
	case !enabled && a.ws != nil:
		a.ws.stop()
		a.ws = nil
	}
}

// wsPollTick reports whether the WebSocket transport owns this distributed
// poll tick. While connected the tick is skipped (notifications drive the
// reads); while disconnected it routes through the coalescing trigger,
// mirroring orbit's polling fallback.
func (a *agent) wsPollTick() bool {
	a.wsMu.Lock()
	ws := a.ws
	a.wsMu.Unlock()
	if ws == nil {
		return false
	}
	if !ws.connected.Load() {
		ws.trigger()
	}
	return true
}

// wsConnected reports whether the WebSocket transport is running and
// connected.
func (a *agent) wsConnected() bool {
	a.wsMu.Lock()
	ws := a.ws
	a.wsMu.Unlock()
	return ws != nil && ws.connected.Load()
}

// wsTransportActive reports whether the WebSocket transport is running.
func (a *agent) wsTransportActive() bool {
	a.wsMu.Lock()
	defer a.wsMu.Unlock()
	return a.ws != nil
}

// distributedNodeKey is the node key sent on distributed read/write calls.
// With the WebSocket transport active the calls go through orbit in real
// fleetd (osquery's tls distributed plugin is replaced by orbit's), so they
// authenticate with the orbit node key via the server's fallback lookup.
func (a *agent) distributedNodeKey() string {
	if a.wsTransportActive() && a.orbitNodeKey != nil {
		return *a.orbitNodeKey
	}
	return a.osqueryNodeKey()
}

// distributedAPIPrefix is the URL prefix for distributed read/write calls.
// osquery's tls distributed plugin is configured with the versioned
// /api/v1/osquery endpoints, while orbit's WebSocket transport calls the
// unversioned /api/osquery aliases.
func (a *agent) distributedAPIPrefix() string {
	if a.wsTransportActive() {
		return "/api/osquery"
	}
	return "/api/v1/osquery"
}

// osqueryConfigViaOrbit reports whether orbit serves osquery its config.
func (a *agent) osqueryConfigViaOrbit() bool {
	return a.osqueryConfigPollInterval.Load() > 0
}

// osqueryConfigFallbackInterval returns the osquery config poll interval of
// an agent whose orbit serves osquery its config over a connected WebSocket,
// and 0 otherwise (the agent polls at its config interval, like orbit while
// disconnected).
func (a *agent) osqueryConfigFallbackInterval() time.Duration {
	poll := a.osqueryConfigPollInterval.Load()
	if poll == 0 {
		return 0
	}
	a.wsMu.Lock()
	ws := a.ws
	a.wsMu.Unlock()
	if ws == nil || !ws.connected.Load() {
		return 0
	}
	return time.Duration(poll) * time.Second
}

// orbitConfigDefaultInterval is orbit's default orbit config poll interval.
const orbitConfigDefaultInterval = 30 * time.Second

// requestOrbitConfig asks for an orbit config fetch now because of a nudge.
// Like orbit, nudges arriving before the pending one is served are merged into
// it.
func (a *agent) requestOrbitConfig() {
	select {
	case a.orbitConfigNudge <- time.Now():
	default:
	}
}

// orbitConfigTransportConnected mirrors orbit's TransportConnected.
func (a *agent) orbitConfigTransportConnected() {
	select {
	case a.orbitConfigConnected <- struct{}{}:
	default:
	}
}

// nextOrbitConfigInterval mirrors orbit's client.OrbitClient
// nextConfigInterval: the server's fallback interval while the WebSocket is
// connected and the config is quiet, the default interval otherwise. The
// simulator runs scripts and installs from the notifications themselves, so a
// quiet config is the only "no local work" signal it needs.
func (a *agent) nextOrbitConfigInterval(cfg *fleet.OrbitConfig) time.Duration {
	if cfg.WebSocketTransport == nil || cfg.WebSocketTransport.OrbitConfigPollInterval == nil ||
		!cfg.Notifications.IsQuiet() {
		return orbitConfigDefaultInterval
	}
	a.wsMu.Lock()
	ws := a.ws
	a.wsMu.Unlock()
	if ws == nil || !ws.connected.Load() {
		return orbitConfigDefaultInterval
	}
	return max(orbitConfigDefaultInterval, time.Duration(*cfg.WebSocketTransport.OrbitConfigPollInterval)*time.Second)
}
