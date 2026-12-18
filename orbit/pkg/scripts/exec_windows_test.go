//go:build windows

package scripts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func writeChildScript(t *testing.T, tail string) (scriptPath, pidFile string) {
	dir := t.TempDir()
	pidFile = filepath.Join(dir, "pid")
	scriptPath = filepath.Join(dir, "script.ps1")
	contents := fmt.Sprintf("$p = Start-Process -FilePath powershell.exe -ArgumentList '-NoProfile','-Command','Start-Sleep -Seconds 600' -NoNewWindow -PassThru\n"+
		"Set-Content -Path '%s' -Value $p.Id -NoNewline\n%s\n", pidFile, tail)
	require.NoError(t, os.WriteFile(scriptPath, []byte(contents), 0o600))
	return scriptPath, pidFile
}

func waitForChildPID(t *testing.T, pidFile string) uint32 {
	var pid uint32
	require.Eventually(t, func() bool {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		parsed, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32)
		pid = uint32(parsed)
		return err == nil
	}, 30*time.Second, 100*time.Millisecond, "script never recorded its child's PID")
	t.Cleanup(func() {
		if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid); err == nil {
			_ = windows.TerminateProcess(h, 1)
			_ = windows.CloseHandle(h)
		}
	})
	return pid
}

func processRunning(t *testing.T, pid uint32) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return false
	}
	if err != nil {
		// Called from require.Eventually's goroutine, where FailNow can't run.
		t.Errorf("open process %d: %v", pid, err)
		return true
	}
	defer windows.CloseHandle(h) //nolint:errcheck
	event, err := windows.WaitForSingleObject(h, 0)
	if err != nil {
		t.Errorf("wait for process %d: %v", pid, err)
		return true
	}
	return event != windows.WAIT_OBJECT_0
}

func TestExecCmdTimeoutKillsChildProcesses(t *testing.T) {
	scriptPath, pidFile := writeChildScript(t, "Start-Sleep -Seconds 600")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		exitCode int
		err      error
	}
	done := make(chan result, 1)
	go func() {
		_, exitCode, err := ExecCmd(ctx, scriptPath, nil)
		done <- result{exitCode, err}
	}()

	pid := waitForChildPID(t, pidFile)
	cancel()
	select {
	case r := <-done:
		require.Error(t, r.err)
		require.Equal(t, -1, r.exitCode)
	case <-time.After(30 * time.Second):
		t.Fatal("ExecCmd did not return after its context was cancelled")
	}

	require.Eventually(t, func() bool {
		return !processRunning(t, pid)
	}, 10*time.Second, 100*time.Millisecond, "child process %d of the timed-out script is still running", pid)
}

func TestExecCmdFinishedScriptKeepsChildProcesses(t *testing.T) {
	scriptPath, pidFile := writeChildScript(t, "exit 0")

	// The child inherits the output pipe, so ExecCmd may return exec.ErrWaitDelay.
	_, exitCode, err := ExecCmd(t.Context(), scriptPath, nil)
	require.True(t, err == nil || errors.Is(err, exec.ErrWaitDelay), err)
	require.Equal(t, 0, exitCode)

	pid := waitForChildPID(t, pidFile)
	require.True(t, processRunning(t, pid), "child process %d of the finished script was killed", pid)
}
