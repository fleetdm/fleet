//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package zerotouch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unsafe"

	"github.com/fleetdm/fleet/v4/orbit/pkg/windows/windowsmdm"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/rs/zerolog/log"
	"golang.org/x/sys/windows"
)

func (s *WindowsSystem) EnrollMDM(args windowsmdm.EnrollmentArgs) error {
	return windowsmdm.Enroll(args)
}

func (s *WindowsSystem) ResolveInterruptedMDMEnrollAttempt(recordPath string) (bool, error) {
	return windowsmdm.ResolveInterruptedAttempt(recordPath)
}

func (s *WindowsSystem) FleetMDMEnrollment() (enrolled, asSetupAccount bool, err error) {
	var sid string
	account, _, _, err := windows.LookupSID("", SetupAccountName)
	switch {
	case err == nil:
		sid = account.String()
	case !errors.Is(err, windows.ERROR_NONE_MAPPED):
		return false, false, fmt.Errorf("look up %s: %w", SetupAccountName, err)
	}
	return windowsmdm.FleetEnrollmentAccount(sid)
}

func (s *WindowsSystem) MDMEnrollmentOnSystem() (bool, error) {
	_, onSystem, err := windowsmdm.FleetEnrollmentAccount(fleet.WindowsSystemAccountSID)
	return onSystem, err
}

// EnrollMDMAsSetupAccount starts fleetd's MDMEnrollCommand as the setup account, logged on as a batch job: no session, no
// desktop, no profile. Windows refuses the enrollment from SYSTEM while nobody is signed in, and accepts it from there.
func (s *WindowsSystem) EnrollMDMAsSetupAccount(args windowsmdm.EnrollmentArgs) (Process, error) {
	input, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	// The process ends with fleetd. A fleetd that restarted wouldn't know of it, and would move the enrollment and delete the
	// account while the call still runs.
	if s.mdmEnrollJob == 0 {
		job, err := newViewJob(false)
		if err != nil {
			return nil, fmt.Errorf("mdm enrollment job: %w", err)
		}
		s.mdmEnrollJob = job
	}
	// Nobody knows the account's password, so it gets a new one to log on with.
	password, changed, err := newSetupAccountPassword()
	switch {
	case err != nil:
		return nil, fmt.Errorf("change the setup account's password: %w", err)
	case !changed:
		return nil, errors.New("the setup account is gone")
	}
	token, err := logonSetupAccountAsBatchJob(password)
	if err != nil {
		return nil, err
	}
	defer token.Close()
	var env *uint16
	if err := windows.CreateEnvironmentBlock(&env, token, false); err != nil {
		return nil, fmt.Errorf("CreateEnvironmentBlock: %w", err)
	}
	defer windows.DestroyEnvironmentBlock(env) //nolint:errcheck

	// The arguments hold the orbit node key, and other processes can read a command line, so they go to the process's input.
	stdin, stdinWriter, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer stdin.Close()
	defer stdinWriter.Close()
	output, outputWriter, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer outputWriter.Close()
	started := false
	defer func() {
		if !started {
			output.Close()
		}
	}()
	// The process inherits these two handles and no other of fleetd's.
	inherited := []windows.Handle{windows.Handle(stdin.Fd()), windows.Handle(outputWriter.Fd())}
	for _, h := range inherited {
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			return nil, fmt.Errorf("SetHandleInformation: %w", err)
		}
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, fmt.Errorf("NewProcThreadAttributeList: %w", err)
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&inherited[0]),
		uintptr(len(inherited))*unsafe.Sizeof(inherited[0])); err != nil {
		return nil, fmt.Errorf("UpdateProcThreadAttribute: %w", err)
	}
	si := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(*si))
	si.Flags, si.StdInput, si.StdOutput, si.StdErr = windows.STARTF_USESTDHANDLES, inherited[0], inherited[1], inherited[1]
	// With an empty name, Windows connects the process to a window station that its own logon session may use.
	si.Desktop = utf16Ptr("")
	pi := &windows.ProcessInformation{}
	cmdline := windows.ComposeCommandLine([]string{s.OrbitPath, MDMEnrollCommand})
	if err := windows.CreateProcessAsUser(token, nil, utf16Ptr(cmdline), nil, nil, true,
		windows.CREATE_SUSPENDED|windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW|windows.EXTENDED_STARTUPINFO_PRESENT,
		env, nil, &si.StartupInfo, pi); err != nil {
		return nil, fmt.Errorf("start mdm enrollment: %w", err)
	}
	defer windows.CloseHandle(pi.Thread) //nolint:errcheck
	err = windows.AssignProcessToJobObject(s.mdmEnrollJob, pi.Process)
	if err == nil {
		_, err = windows.ResumeThread(pi.Thread)
	}
	if err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Process) //nolint:errcheck
		return nil, fmt.Errorf("start mdm enrollment in its job: %w", err)
	}
	started = true
	// What the process prints says why Windows refused, so it goes to fleetd's log. The read ends when the process does.
	outputWriter.Close()
	go func() {
		defer output.Close()
		out, _ := io.ReadAll(io.LimitReader(output, 4096))
		_, _ = io.Copy(io.Discard, output)
		log.Info().Str("output", strings.TrimSpace(string(out))).Msg("windows zero-touch: mdm enrollment as the setup account returned")
	}()
	if _, err := stdinWriter.Write(input); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: write the mdm enrollment's arguments")
	}
	return &windowsProcess{h: pi.Process}, nil
}
