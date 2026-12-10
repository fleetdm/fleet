package main

import (
	"bytes"
	"os"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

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
		log.Info().Msgf("%s waits for orbit to enroll or zero-touch to end", g.name)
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

// zeroTouchOsqueryReady reports whether osquery may start during zero-touch: orbit enrolled (now, or before a restart) or
// zero-touch released the sign-in screen.
func zeroTouchOsqueryReady(nodeKeyPath string, enrolled, released func() bool) func() bool {
	return func() bool {
		if enrolled() || released() {
			return true
		}
		key, err := os.ReadFile(nodeKeyPath)
		return err == nil && len(bytes.TrimSpace(key)) > 0
	}
}
