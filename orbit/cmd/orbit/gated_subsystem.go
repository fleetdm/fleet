package main

import (
	"sync"
	"sync/atomic"
	"time"

	fleetclient "github.com/fleetdm/fleet/v4/client"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/oklog/run"
	"github.com/rs/zerolog/log"
)

// workScope says what a sub-system or config receiver manages. addSubsystem and registerConfigReceiver require one, so new
// code can't skip the decision.
type workScope int

const (
	// agentSelfManagement is fleetd keeping itself running: updates, flags, logging, transport.
	agentSelfManagement workScope = iota + 1
	// hostManagement acts on the host for Fleet: scripts, installs, MDM, disk encryption, osquery. It waits while
	// hostManagementGate is closed.
	hostManagement
)

// hostManagementGate holds back hostManagement work while ready returns false. Windows zero-touch sets ready until Fleet holds
// the host: before that, nobody has signed in, and Fleet's work may belong to a host it knew from an earlier install. With
// ready nil, nothing waits.
type hostManagementGate struct {
	ready func() bool
}

// readyFor returns what work of the scope waits on, or nil when it doesn't wait.
func (h *hostManagementGate) readyFor(scope workScope) func() bool {
	if h == nil || scope != hostManagement {
		return nil
	}
	return h.ready
}

// addSubsystem adds a sub-system to the oklog/run.Group.
func addSubsystem(g *run.Group, gate *hostManagementGate, name string, s subSystem, scope workScope) {
	if ready := gate.readyFor(scope); ready != nil {
		s = newGatedSubsystem(name, s, ready, time.Second)
	}
	g.Add(
		func() error {
			log.Debug().Msgf("start %s", name)

			return s.Execute()
		}, func(err error) {
			log.Info().Err(err).Msgf("interrupt %s", name)

			s.Interrupt(err)
		},
	)
}

type configReceiverRegistrar interface {
	RegisterConfigReceiver(cr fleet.OrbitConfigReceiver)
}

// registerConfigReceiver is the only place orbit registers config receivers (forbidigo rejects other calls).
func registerConfigReceiver(oc configReceiverRegistrar, gate *hostManagementGate, name string, r fleet.OrbitConfigReceiver,
	scope workScope,
) {
	if ready := gate.readyFor(scope); ready != nil {
		r = &gatedReceiver{name: name, r: r, ready: ready}
	}
	oc.RegisterConfigReceiver(r) //nolint:forbidigo // the one allowed call
}

// gatedSubsystem starts a subsystem once ready returns true, checking every interval.
type gatedSubsystem struct {
	name     string
	s        subSystem
	ready    func() bool
	interval time.Duration

	mu          sync.Mutex
	started     bool
	interrupted chan struct{}
	once        sync.Once
}

func newGatedSubsystem(name string, s subSystem, ready func() bool, interval time.Duration) *gatedSubsystem {
	return &gatedSubsystem{name: name, s: s, ready: ready, interval: interval, interrupted: make(chan struct{})}
}

func (g *gatedSubsystem) Execute() error {
	if !g.ready() {
		log.Info().Msgf("%s waits for Fleet to hold the host or zero-touch to end", g.name)
		ticker := time.NewTicker(g.interval)
		defer ticker.Stop()
		for !g.ready() {
			select {
			case <-g.interrupted:
				return nil
			case <-ticker.C:
			}
		}
	}
	g.mu.Lock()
	select {
	case <-g.interrupted:
		g.mu.Unlock()
		return nil
	default:
	}
	g.started = true
	g.mu.Unlock()
	return g.s.Execute()
}

// Interrupt reaches the subsystem only if it started: the extension runner's Interrupt waits for its Execute to return.
func (g *gatedSubsystem) Interrupt(err error) {
	g.once.Do(func() { close(g.interrupted) })
	g.mu.Lock()
	started := g.started
	g.mu.Unlock()
	if started {
		g.s.Interrupt(err)
	}
}

// gatedReceiver passes the orbit config on once ready returns true. A skipped config isn't replayed: the next one carries the
// same notifications.
type gatedReceiver struct {
	name   string
	r      fleet.OrbitConfigReceiver
	ready  func() bool
	logged atomic.Bool
}

func (g *gatedReceiver) Run(cfg *fleet.OrbitConfig) error {
	if !g.ready() {
		if !g.logged.Swap(true) {
			log.Info().Msgf("%s waits for Fleet to hold the host or zero-touch to end", g.name)
		}
		return nil
	}
	return g.r.Run(cfg)
}

// The orbit client picks its poll interval by asking receivers for these, so the gate passes them through.

func (g *gatedReceiver) NeedsFrequentPolling() bool {
	p, ok := g.r.(fleetclient.FrequentPoller)
	return ok && p.NeedsFrequentPolling()
}

func (g *gatedReceiver) QuietNotifications(n *fleet.OrbitConfigNotifications) {
	if q, ok := g.r.(fleetclient.NotificationQuieter); ok {
		q.QuietNotifications(n)
	}
}

// zeroTouchHoldsSignInScreen reports whether Windows zero-touch holds the sign-in screen. released is nil when zero-touch
// didn't start, so there's no gate.
func zeroTouchHoldsSignInScreen(active bool, released func() bool) bool {
	return active && released != nil && !released()
}
