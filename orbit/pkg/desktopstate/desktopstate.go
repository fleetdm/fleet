// Package desktopstate is how orbit (root) tells Fleet Desktop (the logged-in
// user) what it learns over the agent WebSocket: orbit writes a small JSON
// file next to the device token file, and Fleet Desktop reads it on its
// existing timer.
//
// A file read on a timer, rather than a socket or a file watcher: Fleet
// Desktop can't inherit a handle from orbit (on macOS it's launched with
// /usr/bin/open), a root listener would be reachable by every local user, and
// the file is level-triggered, so a Fleet Desktop that starts late reads the
// current state. The read costs nothing; the server requests it saves are the
// point.
package desktopstate

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/atomicfile"
	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/rs/zerolog/log"
)

const (
	// FileName is the state file's name, in the same directory as the device
	// token file.
	FileName = "desktop_state.json"
	// Version is the file format version. Readers ignore other versions.
	Version = 1
	// HeartbeatInterval is how often orbit rewrites the file while it runs,
	// so readers can tell a live orbit from one that crashed or hung after
	// writing Connected.
	HeartbeatInterval = time.Minute
	// StaleAfter is how old a file readers still trust.
	StaleAfter = 3 * HeartbeatInterval
)

// State is the content of the state file.
type State struct {
	Version int `json:"v"`
	// Connected is orbit's agent WebSocket connection state.
	Connected bool `json:"connected"`
	// Generation changes on every desktop notification. Readers compare it for
	// inequality: orbit seeds it from the clock, so a restart doesn't repeat a
	// value.
	Generation int64 `json:"generation"`
	// SummaryPollInterval is the server's fallback summary poll interval, in
	// seconds.
	SummaryPollInterval int       `json:"summary_poll_interval"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// Path returns the state file's path for the device token file at tokenPath.
func Path(tokenPath string) string {
	return filepath.Join(filepath.Dir(tokenPath), FileName)
}

// Read returns the state at path, or nil when it's missing, unparsable, of
// another version, or stale at now. A nil state means Fleet Desktop doesn't
// rely on orbit.
func Read(path string, now time.Time) *State {
	// os.Root opens with FILE_SHARE_DELETE on Windows, so orbit can rename
	// over the file while it's being read.
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	b, err := root.ReadFile(filepath.Base(path))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Debug().Err(err).Msg("read desktop state")
		}
		return nil
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		log.Debug().Err(err).Msg("parse desktop state")
		return nil
	}
	if s.Version != Version || s.SummaryPollInterval <= 0 {
		return nil
	}
	// Either way: a clock moved back also makes the file untrustworthy.
	if age := now.Sub(s.UpdatedAt); age > StaleAfter || age < -StaleAfter {
		return nil
	}
	return &s
}

// Writer maintains the state file in orbit. Its methods write the (tiny) file
// synchronously.
type Writer struct {
	path string
	now  func() time.Time

	mu    sync.Mutex
	state State
	// closed is set once Run returns: orbit is stopping, and the file must
	// not come back.
	closed bool
}

// NewWriter returns a writer for the state file at path. It writes nothing
// until SetPollInterval enables it.
func NewWriter(path string) *Writer {
	return &Writer{
		path:  path,
		now:   time.Now,
		state: State{Version: Version, Generation: time.Now().UnixNano()},
	}
}

// SetConnected records orbit's WebSocket connection state.
func (w *Writer) SetConnected(connected bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state.Connected == connected {
		return
	}
	w.state.Connected = connected
	w.writeLocked()
}

// Nudge records a desktop notification.
func (w *Writer) Nudge() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.state.Generation++
	w.writeLocked()
}

// SetPollInterval sets the server's fallback summary poll interval, in
// seconds. Zero means the server doesn't send desktop notifications: the file
// is removed, and Fleet Desktop polls on its own.
func (w *Writer) SetPollInterval(seconds int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state.SummaryPollInterval == seconds {
		return
	}
	w.state.SummaryPollInterval = seconds
	if seconds <= 0 {
		w.removeLocked()
		return
	}
	w.writeLocked()
}

// Run rewrites the file every HeartbeatInterval until ctx is done, then
// removes it.
func (w *Writer) Run(ctx context.Context) {
	ticker := time.NewTicker(HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			w.mu.Lock()
			w.closed = true
			w.removeLocked()
			w.mu.Unlock()
			return
		case <-ticker.C:
			w.mu.Lock()
			w.writeLocked()
			w.mu.Unlock()
		}
	}
}

// writeLocked writes the state, if enabled. A failed write is retried on the
// next heartbeat.
func (w *Writer) writeLocked() {
	if w.closed || w.state.SummaryPollInterval <= 0 {
		return
	}
	w.state.UpdatedAt = w.now().UTC()
	b, err := json.Marshal(w.state)
	if err != nil {
		log.Error().Err(err).Msg("marshal desktop state")
		return
	}
	// World-readable like the device token file: Fleet Desktop runs as the
	// logged-in user. It holds no secrets.
	if err := atomicfile.Write(w.path, b, constant.DefaultWorldReadableFileMode); err != nil {
		log.Error().Err(err).Msg("write desktop state")
	}
}

func (w *Writer) removeLocked() {
	if err := Remove(w.path); err != nil {
		log.Error().Err(err).Msg("remove desktop state")
	}
}

// Remove deletes the state file at path, if any, and temp files left by
// writes interrupted by a crash.
func Remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmps, _ := filepath.Glob(path + ".*.tmp")
	for _, tmp := range tmps {
		_ = os.Remove(tmp)
	}
	return nil
}
