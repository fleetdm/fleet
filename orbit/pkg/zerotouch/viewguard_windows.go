//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package zerotouch

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"unsafe"

	"github.com/rs/zerolog/log"
	"golang.org/x/sys/windows"
)

var procIsProcessInJob = modkernel32.NewProc("IsProcessInJob")

const (
	// jobObjectMsgNewProcess is JOB_OBJECT_MSG_NEW_PROCESS (winnt.h): a process joined the job; the overlapped pointer is its ID.
	jobObjectMsgNewProcess = 6
	// stopViewGuardKey is the completion key close posts. The job holds its own reference to the port, so closing the
	// broker's handle doesn't wake the watcher.
	stopViewGuardKey = 1
)

// viewGuard contains a way out of the sign-in view that the view's own lockdown missed, whatever WebView2 does: a native
// dialog (a file dialog is a file browser) or a program started from one. It ends any process in the view's job that isn't
// the view or WebView2, and any process of the view account that shows a dialog or a window from outside the job.
type viewGuard struct {
	job          windows.Handle
	port         windows.Handle
	viewUser     *windows.SID
	webViewRoots []string
	done         chan struct{}

	mu        sync.Mutex
	viewImage string // the view executable the broker starts
}

// newViewGuard watches job, which runs the view as the account token belongs to. It must be called before a process joins
// the job, and closed before the job.
func newViewGuard(job windows.Handle, token windows.Token) (*viewGuard, error) {
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("get view account: %w", err)
	}
	viewUser, err := user.User.Sid.Copy()
	if err != nil {
		return nil, fmt.Errorf("copy view account SID: %w", err)
	}
	roots, err := webViewRuntimeRoots()
	if err != nil {
		return nil, err
	}
	port, err := windows.CreateIoCompletionPort(windows.InvalidHandle, 0, 0, 1)
	if err != nil {
		return nil, fmt.Errorf("create view job port: %w", err)
	}
	// JOBOBJECT_ASSOCIATE_COMPLETION_PORT (winnt.h).
	assoc := struct {
		key  uintptr
		port windows.Handle
	}{port: port}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectAssociateCompletionPortInformation,
		uintptr(unsafe.Pointer(&assoc)), uint32(unsafe.Sizeof(assoc))); err != nil {
		windows.CloseHandle(port) //nolint:errcheck
		return nil, fmt.Errorf("watch view job: %w", err)
	}
	g := &viewGuard{job: job, port: port, viewUser: viewUser, webViewRoots: roots, done: make(chan struct{})}
	go g.watchProcesses()
	return g, nil
}

// webViewRuntimeRoots are the folders of the per-machine WebView2 runtime fleetd requires (see WebViewRuntimeInstalled).
// Only administrators can write there, so the view account can't plant a program named like WebView2's.
func webViewRuntimeRoots() ([]string, error) {
	var roots []string
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramFilesX86, windows.FOLDERID_ProgramFiles} {
		dir, err := windows.KnownFolderPath(id, 0)
		if err != nil {
			return nil, fmt.Errorf("find program files: %w", err)
		}
		roots = append(roots, dir+`\Microsoft\EdgeWebView\Application`)
	}
	return roots, nil
}

// allowView allows the executable of a view process the broker started, before the process joins the job. It's allowed by
// image rather than by process ID, which Windows reuses.
func (g *viewGuard) allowView(proc windows.Handle) error {
	image := processImage(proc)
	if image == "" {
		return errors.New("get view executable path")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.viewImage = image
	return nil
}

// checkProcesses vets every process in the view's job: Windows doesn't guarantee the new-process notifications.
func (g *viewGuard) checkProcesses() {
	// JOBOBJECT_BASIC_PROCESS_ID_LIST (winnt.h), with room for far more processes than the view runs.
	var list struct {
		assigned, listed uint32
		ids              [1024]uintptr
	}
	if err := windows.QueryInformationJobObject(g.job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&list)),
		uint32(unsafe.Sizeof(list)), nil); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: list the sign-in view's programs")
		return
	}
	for _, pid := range list.ids[:min(list.listed, uint32(len(list.ids)))] {
		g.vetProcess(uint32(pid))
	}
}

// close stops watching the job's new processes.
func (g *viewGuard) close() {
	if err := windows.PostQueuedCompletionStatus(g.port, 0, stopViewGuardKey, nil); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: stop watching the sign-in view")
	} else {
		<-g.done
	}
	windows.CloseHandle(g.port) //nolint:errcheck
}

func (g *viewGuard) watchProcesses() {
	defer close(g.done)
	for {
		var msg uint32
		var key uintptr
		// The "overlapped pointer" of a job message is a process ID: kept in a uintptr, so the runtime never sees it as a
		// pointer.
		var pid uintptr
		err := windows.GetQueuedCompletionStatus(g.port, &msg, &key, (**windows.Overlapped)(unsafe.Pointer(&pid)), windows.INFINITE)
		switch {
		case err != nil && pid == 0:
			log.Error().Err(err).Msg("windows zero-touch: watch the sign-in view's programs")
			return
		case key == stopViewGuardKey:
			return
		case err == nil && msg == jobObjectMsgNewProcess:
			g.vetProcess(uint32(pid))
		}
	}
}

// vetProcess ends a process in the view's job unless it's the view or WebView2.
func (g *viewGuard) vetProcess(pid uint32) {
	h, err := g.openProcess(pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h) //nolint:errcheck
	// The ID may already belong to another process, if this one exited.
	if inJob, err := g.inJob(h); err == nil && !inJob {
		return
	}
	image := processImage(h)
	g.mu.Lock()
	viewImage := g.viewImage
	g.mu.Unlock()
	if (image != "" && strings.EqualFold(image, viewImage)) || allowedViewProcess(image, g.webViewRoots) {
		return
	}
	err = windows.TerminateProcess(h, 1)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		// The handle has PROCESS_TERMINATE, so the process is already exiting (STATUS_PROCESS_IS_TERMINATING).
		return
	}
	log.Error().Err(err).Uint32("pid", pid).Str("image", image).Msg("windows zero-touch: ended a program the sign-in view started")
}

// checkWindows ends any process of the view account that shows a forbidden window on the calling thread's desktop (the
// sign-in desktop, for the broker). Ending WebView2's browser process ends the view, which the broker starts again.
func (g *viewGuard) checkWindows() {
	for _, hwnd := range topLevelWindows() {
		if !windows.IsWindowVisible(hwnd) {
			continue
		}
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err != nil || pid == 0 {
			continue
		}
		g.vetWindow(hwnd, pid)
	}
}

func (g *viewGuard) vetWindow(hwnd windows.HWND, pid uint32) {
	h, err := g.openProcess(pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h) //nolint:errcheck
	// LogonUI and everything else on the sign-in desktop that isn't the view account's is left alone.
	if !processRunsAs(h, g.viewUser) {
		return
	}
	inJob, err := g.inJob(h)
	if err != nil {
		log.Error().Err(err).Uint32("pid", pid).Msg("windows zero-touch: check a sign-in view window")
		inJob = false // unknown: treated as outside the view, so it's ended
	}
	var buf [256]uint16
	n, _ := windows.GetClassName(hwnd, &buf[0], int32(len(buf)))
	class := windows.UTF16ToString(buf[:n])
	if !forbiddenViewWindow(class, inJob) {
		return
	}
	err = windows.TerminateProcess(h, 1)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		// The handle has PROCESS_TERMINATE, so the process is already exiting (STATUS_PROCESS_IS_TERMINATING).
		return
	}
	log.Error().Err(err).Uint32("pid", pid).Str("class", class).Bool("in_view", inJob).Str("image", processImage(h)).
		Msg("windows zero-touch: ended a program that showed a window on the sign-in screen")
}

func (g *viewGuard) inJob(h windows.Handle) (bool, error) {
	var inJob int32
	if r, _, e := procIsProcessInJob.Call(uintptr(h), uintptr(g.job), uintptr(unsafe.Pointer(&inJob))); r == 0 {
		return false, e
	}
	return inJob != 0, nil
}

// openProcess opens a process to check and end it. With SeDebugPrivilege only protected Windows processes refuse SYSTEM,
// and they still allow a query; a view account process that refuses even that changed its own access control, so the
// whole view (which the broker starts again) is ended, the only way left to end it.
func (g *viewGuard) openProcess(pid uint32) (windows.Handle, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, pid)
	if err == nil || !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return h, err
	}
	if q, qerr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); qerr == nil {
		viewAccount := processRunsAs(q, g.viewUser)
		windows.CloseHandle(q) //nolint:errcheck
		if !viewAccount {
			return 0, err
		}
	}
	log.Error().Err(err).Uint32("pid", pid).Msg("windows zero-touch: a sign-in view program denies access, ending the view")
	_ = windows.TerminateJobObject(g.job, 1)
	return 0, err
}

// processRunsAs reports whether the process runs as sid. A token that denies SYSTEM access counts as the view account's:
// only a process that changed its own token's access control does that.
func processRunsAs(h windows.Handle, sid *windows.SID) bool {
	var t windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &t); err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer t.Close()
	user, err := t.GetTokenUser()
	if err != nil || user == nil {
		return false
	}
	return windows.EqualSid(user.User.Sid, sid)
}

func processImage(h windows.Handle) string {
	var buf [windows.MAX_LONG_PATH]uint16
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

var (
	// foundWindows collects EnumWindows' results. Only the broker's thread enumerates, so it needs no lock.
	foundWindows        []windows.HWND
	enumWindowsCallback = sync.OnceValue(func() uintptr {
		return windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
			foundWindows = append(foundWindows, hwnd)
			return 1
		})
	})
)

// topLevelWindows lists the top-level windows on the calling thread's desktop.
func topLevelWindows() []windows.HWND {
	foundWindows = foundWindows[:0]
	if err := windows.EnumWindows(enumWindowsCallback(), nil); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: list sign-in screen windows")
	}
	return foundWindows
}
