// Package keepawake keeps the computer from going to sleep when it's idle, while fleetd has work that sleep would pause.
package keepawake

import (
	"errors"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// Start keeps the computer awake, and its display on with display, until the returned stop is called or limit passes: work that
// can't end mustn't keep a laptop awake for good. reason is what the operating system shows for it (powercfg /requests on
// Windows). It does nothing where fleetd has no way to ask.
func Start(reason string, display bool, limit time.Duration) (stop func()) {
	return start(acquire, reason, display, limit)
}

func start(acquire func(reason string, display bool) (release func(), err error), reason string, display bool, limit time.Duration,
) (stop func()) {
	if limit <= 0 {
		return func() {}
	}
	release, err := acquire(reason, display)
	if err != nil {
		if !errors.Is(err, errors.ErrUnsupported) {
			log.Error().Err(err).Str("reason", reason).Msg("keep the computer awake")
		}
		return func() {}
	}
	log.Info().Str("reason", reason).Dur("limit", limit).Msg("keeping the computer awake")
	var once sync.Once
	releaseOnce := func() {
		once.Do(func() {
			release()
			log.Info().Str("reason", reason).Msg("no longer keeping the computer awake")
		})
	}
	timer := time.AfterFunc(limit, releaseOnce)
	return func() {
		timer.Stop()
		releaseOnce()
	}
}
