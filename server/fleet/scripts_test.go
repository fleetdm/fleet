package fleet

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/server/mdm/android"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/stretchr/testify/require"
)

func TestScriptValidate(t *testing.T) {
	tests := []struct {
		name    string
		script  Script
		wantErr error
	}{
		{
			name: "valid script",
			script: Script{
				Name:           "test.sh",
				ScriptContents: "valid",
			},
			wantErr: nil,
		},
		{
			name: "valid python script",
			script: Script{
				Name:           "test.py",
				ScriptContents: "#!/usr/bin/env python3\nprint('hi')",
			},
			wantErr: nil,
		},
		{
			name: "empty name",
			script: Script{
				Name:           "",
				ScriptContents: "valid",
			},
			wantErr: errors.New("The file name must not be empty."),
		},
		{
			name: "name with a slash",
			script: Script{
				Name:           "a/test.sh",
				ScriptContents: "valid",
			},
			wantErr: errors.New(`The file name must not contain "/" or "\".`),
		},
		{
			name: "name with a backslash",
			script: Script{
				Name:           `a\test.ps1`,
				ScriptContents: "valid",
			},
			wantErr: errors.New(`The file name must not contain "/" or "\".`),
		},
		{
			name: "invalid extension",
			script: Script{
				Name:           "test.txt",
				ScriptContents: "valid",
			},
			wantErr: errors.New("File type not supported. Only .sh, .py, and .ps1 file types are allowed."),
		},
		{
			name: "invalid script content",
			script: Script{
				Name:           "test.sh",
				ScriptContents: "",
			},
			wantErr: errors.New("Script contents must not be empty."),
		},
		{
			name: "ps1 with pwsh shebang",
			script: Script{
				Name:           "test.ps1",
				ScriptContents: "#!/usr/bin/pwsh\nWrite-Host hi",
			},
			wantErr: errors.New(`PowerShell scripts must not start with a shebang ("#!").`),
		},
		{
			name: "ps1 with env pwsh shebang",
			script: Script{
				Name:           "test.ps1",
				ScriptContents: "#!/usr/bin/env pwsh\nWrite-Host hi",
			},
			wantErr: errors.New(`PowerShell scripts must not start with a shebang ("#!").`),
		},
		{
			name: "ps1 with shell shebang",
			script: Script{
				Name:           "test.ps1",
				ScriptContents: "#!/bin/bash\nWrite-Host hi",
			},
			wantErr: errors.New(`PowerShell scripts must not start with a shebang ("#!").`),
		},
		{
			name: "ps1 without shebang",
			script: Script{
				Name:           "test.ps1",
				ScriptContents: "Write-Host hi",
			},
			wantErr: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.script.ValidateNewScript()
			require.Equal(t, tt.wantErr, err)
		})
	}
}

func TestValidateScriptPlatform(t *testing.T) {
	tests := []struct {
		name       string
		scriptName string
		platform   string
		want       bool
	}{
		{"sh on darwin", "run.sh", "darwin", true},
		{"sh on ubuntu", "run.sh", "ubuntu", true},
		{"sh on windows", "run.sh", "windows", false},
		{"upper-case sh on darwin", "RUN.SH", "darwin", true},
		{"upper-case sh on windows", "RUN.SH", "windows", false},
		{"py on darwin", "hello.py", "darwin", true},
		{"py on linux", "hello.py", "linux", true},
		{"py on windows", "hello.py", "windows", false},
		{"upper-case py on darwin", "HELLO.PY", "darwin", true},
		{"upper-case py on linux", "HELLO.PY", "linux", true},
		{"upper-case py on windows", "HELLO.PY", "windows", false},
		{"mixed-case py on darwin", "Hello.Py", "darwin", true},
		{"ps1 on windows", "win.ps1", "windows", true},
		{"ps1 on darwin", "win.ps1", "darwin", false},
		{"upper-case ps1 on windows", "WIN.PS1", "windows", true},
		{"upper-case ps1 on darwin", "WIN.PS1", "darwin", false},
		{"unknown ext on darwin", "run.txt", "darwin", false},
		{"no ext on windows", "run", "windows", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, ValidateScriptPlatform(tt.scriptName, tt.platform))
		})
	}
}

func TestValidateShebang(t *testing.T) {
	tests := []struct {
		name          string
		contents      string
		directExecute bool
		err           error
	}{
		{
			name:          "no shebang",
			contents:      "echo hi",
			directExecute: false,
		},
		{
			name:          "posix shebang",
			contents:      "#!/bin/sh\necho hi",
			directExecute: true,
		},
		{
			name:          "zsh shebang",
			contents:      "#!/bin/zsh\necho hi",
			directExecute: true,
		},
		{
			name:          "bash shebang",
			contents:      "#!/bin/bash\necho hi",
			directExecute: true,
		},
		{
			name:          "zsh shebang with args",
			contents:      "#!/bin/zsh -x\necho hi",
			directExecute: true,
		},
		{
			name:          "python3 env shebang",
			contents:      "#!/usr/bin/env python3\nprint('hi')",
			directExecute: true,
		},
		{
			name:          "python3 direct shebang",
			contents:      "#!/usr/bin/python3\nprint('hi')",
			directExecute: true,
		},
		{
			name:          "python3 env shebang with args",
			contents:      "#!/usr/bin/env python3 -u\nprint('hi')",
			directExecute: true,
		},
		{
			name:          "shebang with unsupported interpreter",
			contents:      "#!/bin/ksh\necho hi",
			directExecute: false,
			err:           ErrUnsupportedInterpreter,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			directExecute, err := ValidateShebang(tc.contents)
			require.Equal(t, tc.directExecute, directExecute)
			require.ErrorIs(t, tc.err, err)
		})
	}
}

func TestValidateHostScriptContents(t *testing.T) {
	tests := []struct {
		name      string
		script    string
		isUnsaved bool
		wantErr   error
	}{
		{
			name:    "empty script",
			script:  "",
			wantErr: errors.New("Script contents must not be empty."),
		},
		{
			name:    "too large by byte count (saved)",
			script:  strings.Repeat("a", utf8.UTFMax*SavedScriptMaxRuneLen+1),
			wantErr: errors.New("Script is too large. It's limited to 500,000 characters (approximately 10,000 lines)."),
		},
		{
			name:      "too large by byte count (unsaved)",
			script:    strings.Repeat("a", utf8.UTFMax*UnsavedScriptMaxRuneLen+1),
			isUnsaved: true,
			wantErr:   errors.New("Script is too large. It's limited to 10,000 characters (approximately 125 lines)."),
		},
		{
			name:    "too large by rune count (saved)",
			script:  strings.Repeat("🙂", SavedScriptMaxRuneLen+1),
			wantErr: errors.New("Script is too large. It's limited to 500,000 characters (approximately 10,000 lines)."),
		},
		{
			name:      "too large by byte count (unsaved)",
			script:    strings.Repeat("a", utf8.UTFMax*UnsavedScriptMaxRuneLen+1),
			isUnsaved: true,
			wantErr:   errors.New("Script is too large. It's limited to 10,000 characters (approximately 125 lines)."),
		},
		{
			name:    "invalid utf8 encoding",
			script:  string([]byte{0xff, 0xfe, 0xfd}),
			wantErr: errors.New("Wrong data format. Only plain text allowed."),
		},
		{
			name:    "unsupported interpreter",
			script:  "#!/bin/ksh\necho 'hello'",
			wantErr: ErrUnsupportedInterpreter,
		},
		{
			name:    "valid script",
			script:  "#!/bin/sh\necho 'hello'",
			wantErr: nil,
		},
		{
			name:    "valid bash script",
			script:  "#!/bin/bash\necho 'hello'",
			wantErr: nil,
		},
		{
			name:    "valid bash script",
			script:  "#!/usr/bin/bash\necho 'hello'",
			wantErr: nil,
		},
		{
			name:    "valid zsh script",
			script:  "#!/bin/zsh\necho 'hello'",
			wantErr: nil,
		},
		{
			name:    "valid zsh script",
			script:  "#!/usr/bin/zsh\necho 'hello'",
			wantErr: nil,
		},
		{
			name:    "valid python script",
			script:  "#!/usr/bin/env python3\nprint('hello')",
			wantErr: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateHostScriptContents(tt.script, !tt.isUnsaved)
			require.Equal(t, tt.wantErr, err)
		})
	}
}

func TestValidateSoftwareInstallerScript(t *testing.T) {
	tests := []struct {
		name     string
		script   string
		platform string
		wantErr  error
	}{
		{
			name:     "empty script is valid (darwin)",
			script:   "",
			platform: "darwin",
			wantErr:  nil,
		},
		{
			name:     "empty script is valid (windows)",
			script:   "",
			platform: "windows",
			wantErr:  nil,
		},
		{
			name:     "empty script is valid (linux)",
			script:   "",
			platform: "linux",
			wantErr:  nil,
		},
		{
			name:     "valid shell script with bash shebang on darwin",
			script:   "#!/bin/bash\necho hello",
			platform: "darwin",
			wantErr:  nil,
		},
		{
			name:     "valid shell script with sh shebang on darwin",
			script:   "#!/bin/sh\necho hello",
			platform: "darwin",
			wantErr:  nil,
		},
		{
			name:     "valid shell script with zsh shebang on darwin",
			script:   "#!/bin/zsh\necho hello",
			platform: "darwin",
			wantErr:  nil,
		},
		{
			name:     "valid shell script with no shebang on darwin",
			script:   "echo hello",
			platform: "darwin",
			wantErr:  nil,
		},
		{
			name:     "valid shell script with bash shebang on linux",
			script:   "#!/bin/bash\necho hello",
			platform: "linux",
			wantErr:  nil,
		},
		{
			name:     "valid shell script with no shebang on linux",
			script:   "echo hello",
			platform: "linux",
			wantErr:  nil,
		},
		{
			name:     "unsupported interpreter on darwin",
			script:   "#!/usr/bin/perl\nprint 'hello'",
			platform: "darwin",
			wantErr:  ErrUnsupportedShellInterpreter,
		},
		{
			name:     "unsupported interpreter on linux",
			script:   "#!/usr/bin/perl\nprint 'hello'",
			platform: "linux",
			wantErr:  ErrUnsupportedShellInterpreter,
		},
		{
			name:     "unsupported interpreter on windows is OK (shebang not checked)",
			script:   "#!/usr/bin/perl\nprint 'hello'",
			platform: "windows",
			wantErr:  nil,
		},
		{
			name:     "valid powershell content on windows",
			script:   "Write-Host 'hello'",
			platform: "windows",
			wantErr:  nil,
		},
		{
			name:     "too large by byte count (darwin)",
			script:   strings.Repeat("a", utf8.UTFMax*SavedScriptMaxRuneLen+1),
			platform: "darwin",
			wantErr:  errors.New(RunScriptSavedMaxLenErrMsg),
		},
		{
			name:     "too large by rune count (darwin)",
			script:   strings.Repeat("🙂", SavedScriptMaxRuneLen+1),
			platform: "darwin",
			wantErr:  errors.New(RunScriptSavedMaxLenErrMsg),
		},
		{
			name:     "too large by byte count (windows)",
			script:   strings.Repeat("a", utf8.UTFMax*SavedScriptMaxRuneLen+1),
			platform: "windows",
			wantErr:  errors.New(RunScriptSavedMaxLenErrMsg),
		},
		{
			name:     "too large by byte count (linux)",
			script:   strings.Repeat("a", utf8.UTFMax*SavedScriptMaxRuneLen+1),
			platform: "linux",
			wantErr:  errors.New(RunScriptSavedMaxLenErrMsg),
		},
		{
			name:     "invalid utf8 encoding (darwin)",
			script:   string([]byte{0xff, 0xfe, 0xfd}),
			platform: "darwin",
			wantErr:  errors.New("Wrong data format. Only plain text allowed."),
		},
		{
			name:     "invalid utf8 encoding (windows)",
			script:   string([]byte{0xff, 0xfe, 0xfd}),
			platform: "windows",
			wantErr:  errors.New("Wrong data format. Only plain text allowed."),
		},
		{
			name:     "invalid utf8 encoding (linux)",
			script:   string([]byte{0xff, 0xfe, 0xfd}),
			platform: "linux",
			wantErr:  errors.New("Wrong data format. Only plain text allowed."),
		},
		{
			name:     "at exactly the size limit is valid",
			script:   strings.Repeat("a", SavedScriptMaxRuneLen),
			platform: "darwin",
			wantErr:  nil,
		},
		{
			name:     "python shebang is rejected on darwin (software installer scripts are shell only)",
			script:   "#!/usr/bin/env python3\nprint('hello')",
			platform: "darwin",
			wantErr:  ErrUnsupportedShellInterpreter,
		},
		{
			name:     "python shebang is rejected on linux (software installer scripts are shell only)",
			script:   "#!/usr/bin/env python3\nprint('hello')",
			platform: "linux",
			wantErr:  ErrUnsupportedShellInterpreter,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSoftwareInstallerScript(tt.script, tt.platform)
			require.Equal(t, tt.wantErr, err)
		})
	}
}

func TestHostTimeout(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name              string
		hostScriptResult  HostScriptResult
		waitForResultTime time.Duration
		expectedResult    bool
	}{
		{
			name: "sync exitcode nil timeout passed",
			hostScriptResult: HostScriptResult{
				SyncRequest: true,
				ExitCode:    nil,
				CreatedAt:   now.Add(-10 * time.Minute),
			},
			waitForResultTime: 5 * time.Minute,
			expectedResult:    true,
		},
		{
			name: "sync exitcode nil timeout not passed",
			hostScriptResult: HostScriptResult{
				SyncRequest: true,
				ExitCode:    nil,
				CreatedAt:   now.Add(-3 * time.Minute),
			},
			waitForResultTime: 5 * time.Minute,
			expectedResult:    false,
		},
		{
			name: "sync exitcode set",
			hostScriptResult: HostScriptResult{
				SyncRequest: true,
				ExitCode:    new(int64),
				CreatedAt:   now.Add(-10 * time.Minute),
			},
			waitForResultTime: 5 * time.Minute,
			expectedResult:    false,
		},
		{
			name: "async exitcode nil",
			hostScriptResult: HostScriptResult{
				SyncRequest: false,
				ExitCode:    nil,
				CreatedAt:   now.Add(-10 * time.Minute),
			},
			waitForResultTime: 5 * time.Minute,
			expectedResult:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.hostScriptResult.HostTimeout(tt.waitForResultTime)
			require.Equal(t, tt.expectedResult, result)
		})
	}
}

func TestUserMessage(t *testing.T) {
	hsr := HostScriptResult{}

	// host timeout true
	m := hsr.UserMessage(true, ptr.Int(0))
	require.Equal(t, RunScriptHostTimeoutErrMsg, m)

	// nil exit code with timeout
	hsr.SyncRequest = true
	hsr.CreatedAt = time.Now().Add(-10 * time.Minute)
	m = hsr.UserMessage(false, ptr.Int(0))
	require.Equal(t, RunScriptHostTimeoutErrMsg, m)

	// nil exit code without timeout
	hsr.SyncRequest = true
	hsr.CreatedAt = time.Now().Add(-3 * time.Minute)
	m = hsr.UserMessage(false, ptr.Int(0))
	require.Equal(t, RunScriptAlreadyRunningErrMsg, m)

	// exit code set, sync request false
	hsr.SyncRequest = false
	m = hsr.UserMessage(false, ptr.Int(0))
	require.Equal(t, RunScriptAsyncScriptEnqueuedMsg, m)

	// use default timeout value in err if 0
	hsr.ExitCode = ptr.Int64(-1)
	m = hsr.UserMessage(false, ptr.Int(0))
	require.Equal(t, "Timeout. Fleet stopped the script after 300 seconds to protect host performance.", m)

	// use default timeout value in err if nil
	m = hsr.UserMessage(false, nil)
	require.Equal(t, "Timeout. Fleet stopped the script after 300 seconds to protect host performance.", m)

	// use provided timeout value in err
	m = hsr.UserMessage(false, ptr.Int(30))
	require.Equal(t, "Timeout. Fleet stopped the script after 30 seconds to protect host performance.", m)

	// run script disabled error
	hsr.ExitCode = ptr.Int64(-2)
	m = hsr.UserMessage(false, ptr.Int(0))
	require.Equal(t, RunScriptDisabledErrMsg, m)
}

func TestHostLockWipeStatusAndroidUnlockPIN(t *testing.T) {
	ackedAt := time.Date(2026, 11, 11, 10, 30, 0, 0, time.UTC)
	resetPassword := &MDMCommand{RequestType: string(android.MDMAndroidCommandTypeResetPassword)}
	acked := &MDMCommandResult{Status: string(android.MDMAndroidCommandStatusAcknowledged), UpdatedAt: ackedAt}

	cases := []struct {
		name   string
		status HostLockWipeStatus
		want   bool
	}{
		{
			name:   "acknowledged lock with a PIN",
			status: HostLockWipeStatus{HostFleetPlatform: "android", UnlockPIN: "135792", LockMDMCommand: resetPassword, LockMDMCommandResult: acked},
			want:   true,
		},
		{
			name:   "pending lock",
			status: HostLockWipeStatus{HostFleetPlatform: "android", UnlockPIN: "135792", LockMDMCommand: resetPassword},
		},
		{
			name: "failed lock",
			status: HostLockWipeStatus{
				HostFleetPlatform: "android", UnlockPIN: "135792", LockMDMCommand: resetPassword,
				LockMDMCommandResult: &MDMCommandResult{Status: string(android.MDMAndroidCommandStatusError), UpdatedAt: ackedAt},
			},
		},
		{
			name: "lock from before Fleet 5",
			status: HostLockWipeStatus{
				HostFleetPlatform: "android", LockMDMCommand: &MDMCommand{RequestType: string(android.MDMAndroidCommandTypeLock)},
				LockMDMCommandResult: acked,
			},
		},
		{
			name:   "no PIN",
			status: HostLockWipeStatus{HostFleetPlatform: "android", LockMDMCommand: resetPassword, LockMDMCommandResult: acked},
		},
		{
			name:   "never locked",
			status: HostLockWipeStatus{HostFleetPlatform: "android"},
		},
		{
			name: "wiped after the lock",
			status: HostLockWipeStatus{
				HostFleetPlatform: "android", UnlockPIN: "135792", LockMDMCommand: resetPassword, LockMDMCommandResult: acked,
				WipeMDMCommand:       &MDMCommand{RequestType: "WIPE"},
				WipeMDMCommandResult: &MDMCommandResult{Status: string(android.MDMAndroidCommandStatusAcknowledged), UpdatedAt: ackedAt.Add(time.Minute)},
			},
		},
		{
			name:   "macOS lock with a PIN",
			status: HostLockWipeStatus{HostFleetPlatform: "darwin", UnlockPIN: "135792", LockMDMCommand: resetPassword, LockMDMCommandResult: acked},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.status.IsAndroidUnlockPINAvailable())
			if tc.want {
				require.Equal(t, ackedAt, tc.status.AndroidLockedAt())
			} else {
				require.True(t, tc.status.AndroidLockedAt().IsZero())
			}
			// Android is never reported as locked, so Lock and Wipe stay available.
			if tc.status.HostFleetPlatform == "android" && !tc.status.IsWiped() {
				require.False(t, tc.status.IsLocked())
				require.Equal(t, DeviceStatusUnlocked, tc.status.DeviceStatus())
			}
		})
	}
}
