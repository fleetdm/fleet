//go:build windows

package scripts

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/rs/zerolog/log"
	"golang.org/x/sys/windows"
)

func ExecCmd(ctx context.Context, scriptPath string, env []string) (output []byte, exitCode int, err error) {
	// initialize to -1 in case the process never starts
	exitCode = -1

	// for Windows, we execute the file with powershell.
	cmd := exec.CommandContext(ctx, "powershell", "-MTA", "-ExecutionPolicy", "Bypass", "-File", scriptPath)
	cmd.Env = env
	cmd.Dir = filepath.Dir(scriptPath)

	// PowerShell runs in a job object so a timeout also stops the processes the
	// script started. The job has no kill-on-close limit, so processes left
	// running by a script that finishes on its own keep running.
	var job atomic.Uintptr
	cmd.Cancel = func() error {
		if h := job.Load(); h != 0 {
			return windows.TerminateJobObject(windows.Handle(h), 1)
		}
		return cmd.Process.Kill()
	}
	cmd.WaitDelay = time.Second

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		return nil, -1, err
	}
	if h, err := newProcessJob(cmd.Process.Pid); err != nil {
		log.Warn().Err(err).Str("script", scriptPath).Msg("running script outside a job object; a timeout stops only PowerShell")
	} else {
		defer windows.CloseHandle(h) //nolint:errcheck
		job.Store(uintptr(h))
	}
	err = cmd.Wait()
	output = buf.Bytes()

	// we still check if the context was cancelled before setting an exitCode !=
	// -1, as killing a process on Windows is not straightforward (see the
	// WaitDelay documentation) and may have timed out even if exit code is
	// reported as 1, so keep it to -1 in that case so that all user messages are
	// as expected.
	if cmd.ProcessState != nil && ctx.Err() == nil {
		// The windows exit code is a 32-bit unsigned integer, but the
		// interpreter treats it like a signed integer. When a process
		// is killed, it returns 0xFFFFFFFF (interpreted as -1). We
		// convert the integer to an signed 32-bit integer to flip it
		// to a -1 to match our expectations, and fit in our db column.
		//
		// https://en.wikipedia.org/wiki/Exit_status#Windows
		exitCode = int(int32(cmd.ProcessState.ExitCode())) // nolint:gosec
	}
	return output, exitCode, err
}

func newProcessJob(pid int) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("create job object: %w", err)
	}
	// Without BREAKAWAY_OK, a process the script starts with
	// CREATE_BREAKAWAY_FROM_JOB fails to start instead of leaving the job.
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil { //nolint:gosec // G103: the Win32 call takes a pointer to the limit struct
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("allow breakaway from job object: %w", err)
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid)) // nolint:gosec // G115: a PID fits in uint32
	if err == nil {
		err = windows.AssignProcessToJobObject(job, h)
		_ = windows.CloseHandle(h)
	}
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("add script process to job object: %w", err)
	}
	return job, nil
}
