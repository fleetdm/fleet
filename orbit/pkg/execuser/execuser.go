// Package execuser is used to run applications from a high privilege user (root on Unix,
// SYSTEM service on Windows) as the current login user.
package execuser

import (
	"time"
)

type eopts struct {
	env        [][2]string
	args       [][2]string
	stderrPath string //nolint:unused
	timeout    time.Duration
	user       string
	// xdgSessionEnv is only used on Linux.
	xdgSessionEnv bool
	// startupWait is only used on Linux.
	startupWait time.Duration
}

// Option allows configuring the application.
type Option func(*eopts)

// WithEnv sets environment variables for the application.
func WithEnv(name, value string) Option {
	return func(a *eopts) {
		a.env = append(a.env, [2]string{name, value})
	}
}

// WithArg sets command line arguments for the application.
func WithArg(name, value string) Option {
	return func(a *eopts) {
		a.args = append(a.args, [2]string{name, value})
	}
}

// WithTimeout sets the timeout for the application. Currently only supported on Linux.
func WithTimeout(duration time.Duration) Option {
	return func(a *eopts) {
		a.timeout = duration
	}
}

// WithUser sets the user to run the application as. Currently only supported on MacOS.
func WithUser(user string) Option {
	return func(a *eopts) {
		a.user = user
	}
}

// WithXDGSessionEnv sets XDG_RUNTIME_DIR and XDG_SESSION_TYPE for the login user's
// GUI session, which sudo otherwise resets. Currently only supported on Linux.
func WithXDGSessionEnv() Option {
	return func(a *eopts) {
		a.xdgSessionEnv = true
	}
}

// WithStartupWait makes Run wait up to duration for the application to exit, and return an error if it exits with a
// failure in that time. Currently only supported on Linux.
func WithStartupWait(duration time.Duration) Option {
	return func(a *eopts) {
		a.startupWait = duration
	}
}

// Run runs an application as the current login user.
// It assumes the caller is running with high privileges (root on Unix, SYSTEM on Windows).
//
// It returns after starting the child process, unless WithStartupWait is set.
func Run(path string, opts ...Option) (lastLogs string, err error) {
	var o eopts
	for _, fn := range opts {
		fn(&o)
	}
	return run(path, o)
}

// RunWithOutput runs an application as the current login user and returns its output.
// It assumes the caller is running with high privileges (root on UNIX).
//
// It blocks until the child process exits.
// Non ExitError errors return with a -1 exitCode.
func RunWithOutput(path string, opts ...Option) (output []byte, exitCode int, err error) {
	var o eopts
	for _, fn := range opts {
		fn(&o)
	}
	return runWithOutput(path, o)
}
