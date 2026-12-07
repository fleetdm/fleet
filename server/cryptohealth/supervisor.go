package cryptohealth

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	fleethttp "github.com/fleetdm/fleet/v4/pkg/fleethttp"
)

const (
	binaryName = "cryptohealth"

	healthCheckRetries  = 10
	healthCheckInterval = 500 * time.Millisecond

	backoffInitial = 1 * time.Second
	backoffMax     = 60 * time.Second
	stableAfter    = 30 * time.Second

	stopGracePeriod = 5 * time.Second
)

// Supervisor manages the cryptohealth child process lifecycle.
type Supervisor struct {
	binPath string
	port    int
	logger  *slog.Logger

	mu      sync.Mutex
	cmd     *exec.Cmd
	cancel  context.CancelFunc
	stopped chan struct{}
}

// New creates a Supervisor. If binPath is empty, the binary is located
// automatically: first in the same directory as the running fleet binary,
// then on $PATH.
func New(binPath string, port int, logger *slog.Logger) *Supervisor {
	return &Supervisor{
		binPath: binPath,
		port:    port,
		logger:  logger.With("component", "cryptohealth-supervisor"),
	}
}

// Start launches the cryptohealth child process and a watchdog goroutine
// that restarts it on unexpected exits. The provided context controls
// the watchdog: when cancelled the watchdog stops restarting.
func (s *Supervisor) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cmd != nil {
		return fmt.Errorf("cryptohealth already running")
	}

	bin, err := s.resolveBinary()
	if err != nil {
		return fmt.Errorf("resolve cryptohealth binary: %w", err)
	}

	watchCtx, watchCancel := context.WithCancel(ctx)
	s.cancel = watchCancel
	s.stopped = make(chan struct{})

	if err := s.startProcess(bin); err != nil {
		watchCancel()
		return fmt.Errorf("start cryptohealth process: %w", err)
	}

	if err := s.waitHealthy(); err != nil {
		// Process started but health check failed; kill it and bail.
		s.killProcess()
		watchCancel()
		s.cmd = nil
		return fmt.Errorf("cryptohealth health check: %w", err)
	}

	go s.watchdog(watchCtx, bin)
	return nil
}

// Stop gracefully shuts down the child process. It cancels the watchdog
// (preventing restarts), sends SIGTERM to the child, and waits for it to
// exit. If the child does not exit within the grace period, it is killed.
func (s *Supervisor) Stop() error {
	s.mu.Lock()
	cancel := s.cancel
	cmd := s.cmd
	s.mu.Unlock()

	if cancel == nil {
		return nil
	}

	// Cancel the watchdog so it won't restart the process.
	cancel()

	// Send SIGTERM so the child exits and the watchdog's cmd.Wait unblocks.
	if cmd != nil && cmd.Process != nil {
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			s.logger.Info("SIGTERM failed (process may already be stopped)", "err", err)
		}
	}

	// Wait for the watchdog goroutine to observe the exit and return.
	if s.stopped != nil {
		select {
		case <-s.stopped:
		case <-time.After(stopGracePeriod):
			s.logger.Warn("cryptohealth did not stop in time, sending SIGKILL")
			s.mu.Lock()
			s.killProcess()
			s.mu.Unlock()
			<-s.stopped
		}
	}

	s.logger.Info("cryptohealth supervisor stopped")
	return nil
}

func (s *Supervisor) resolveBinary() (string, error) {
	if s.binPath != "" {
		if _, err := os.Stat(s.binPath); err != nil {
			return "", fmt.Errorf("specified binary not found: %w", err)
		}
		return s.binPath, nil
	}

	// Check the same directory as the running fleet binary.
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), binaryName)
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}

	// Fall back to $PATH.
	p, err := exec.LookPath(binaryName)
	if err != nil {
		return "", fmt.Errorf("cryptohealth binary not found in fleet directory or $PATH")
	}
	return p, nil
}

func (s *Supervisor) startProcess(bin string) error {
	cmd := exec.Command(bin, "--port", fmt.Sprintf("%d", s.port))

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("exec: %w", err)
	}

	s.cmd = cmd
	go s.pipeOutput("stdout", stdout)
	go s.pipeOutput("stderr", stderr)

	s.logger.Info("cryptohealth process started", "pid", cmd.Process.Pid, "port", s.port)
	return nil
}

func (s *Supervisor) pipeOutput(stream string, r io.Reader) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		s.logger.Info("cryptohealth", "stream", stream, "msg", scanner.Text())
	}
}

func (s *Supervisor) waitHealthy() error {
	url := fmt.Sprintf("http://127.0.0.1:%d/healthz", s.port)
	client := fleethttp.NewClient(fleethttp.WithTimeout(2 * time.Second))

	for i := range healthCheckRetries {
		resp, err := client.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				s.logger.Info("cryptohealth health check passed", "attempt", i+1)
				return nil
			}
		}
		time.Sleep(healthCheckInterval)
	}
	return fmt.Errorf("health check failed after %d attempts", healthCheckRetries)
}

func (s *Supervisor) watchdog(ctx context.Context, bin string) {
	defer close(s.stopped)
	backoff := backoffInitial

	for {
		startedAt := time.Now()

		// Wait for the child to exit.
		err := s.cmd.Wait()

		// If the parent context is done, the watchdog should not restart.
		if ctx.Err() != nil {
			return
		}

		s.logger.Warn("cryptohealth process exited unexpectedly", "err", err)

		// Reset backoff if the process was stable.
		if time.Since(startedAt) >= stableAfter {
			backoff = backoffInitial
		}

		s.logger.Info("restarting cryptohealth", "backoff", backoff)

		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return
		}

		s.mu.Lock()
		if err := s.startProcess(bin); err != nil {
			s.logger.Error("failed to restart cryptohealth", "err", err)
			s.mu.Unlock()

			// Increase backoff and retry.
			backoff = min(backoff*2, backoffMax)
			continue
		}
		s.mu.Unlock()

		if err := s.waitHealthy(); err != nil {
			s.logger.Error("cryptohealth health check failed after restart", "err", err)
			s.mu.Lock()
			s.killProcess()
			s.mu.Unlock()

			backoff = min(backoff*2, backoffMax)
			continue
		}

		// Successful restart; reset backoff.
		backoff = backoffInitial
	}
}


func (s *Supervisor) killProcess() {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
		_ = s.cmd.Wait()
	}
}
