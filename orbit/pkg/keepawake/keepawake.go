// Package keepawake keeps the computer from going to sleep when it's idle, while fleetd has work that sleep would pause.
package keepawake

import (
	"errors"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// retakeInterval is how often fleetd takes the request anew. Windows ends a request when someone puts the computer to sleep, and
// fleetd can't tell.
const retakeInterval = 30 * time.Second

// Start keeps the computer awake until the returned stop is called or limit passes: work that can't end mustn't keep a laptop
// awake for good. The display may still turn off. reason is what the operating system shows for it (powercfg /requests on
// Windows). It does nothing where fleetd has no way to ask.
func Start(reason string, limit time.Duration) (stop func()) {
	return start(acquire, reason, limit, retakeInterval)
}

func start(acquire func(reason string) (release func(), err error), reason string, limit, retake time.Duration) (stop func()) {
	if limit <= 0 {
		return func() {}
	}
	release, err := acquire(reason)
	if err != nil {
		if !errors.Is(err, errors.ErrUnsupported) {
			log.Error().Err(err).Str("reason", reason).Msg("keep the computer awake")
		}
		return func() {}
	}
	log.Info().Str("reason", reason).Dur("limit", limit).Msg("keeping the computer awake")
	stopped, released := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(released)
		deadline, ticker := time.NewTimer(limit), time.NewTicker(retake)
		defer deadline.Stop()
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				// The new request is taken before the old one is released, so the computer is never without one.
				if fresh, err := acquire(reason); err == nil {
					release()
					release = fresh
				}
				continue
			case <-deadline.C:
			case <-stopped:
			}
			release()
			log.Info().Str("reason", reason).Msg("no longer keeping the computer awake")
			return
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(stopped) })
		<-released
	}
}
