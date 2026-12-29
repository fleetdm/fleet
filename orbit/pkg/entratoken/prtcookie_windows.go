//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package entratoken

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"golang.org/x/sys/windows"
)

var (
	modole32                      = windows.NewLazySystemDLL("ole32.dll")
	procCoCreateInstance          = modole32.NewProc("CoCreateInstance")
	modnetapi32                   = windows.NewLazySystemDLL("netapi32.dll")
	procNetGetAadJoinInformation  = modnetapi32.NewProc("NetGetAadJoinInformation")
	procNetFreeAadJoinInformation = modnetapi32.NewProc("NetFreeAadJoinInformation")

	// ProofOfPossessionCookieInfoManager, which returns the PRT SSO cookies for a URL.
	clsidCookieInfoManager = windows.GUID{Data1: 0xA9927F85, Data2: 0xA304, Data3: 0x4390, Data4: [8]byte{0x8B, 0x23, 0xA7, 0x5F, 0x1C, 0x66, 0x86, 0x00}}
	iidCookieInfoManager   = windows.GUID{Data1: 0xCDAECE56, Data2: 0x4EDF, Data3: 0x43DF, Data4: [8]byte{0xB1, 0x13, 0x88, 0xE4, 0x55, 0x6F, 0xA1, 0xBB}}
)

const dsregDeviceJoin = 1

// GetIDTokenAsLoggedInUser runs this executable's entra-device-token command as the logged-in
// user, so the cookie API runs in that user's session. There it also returns the PRT SSO cookie
// of a work account the user added to Windows, which is how a device becomes Entra registered.
func GetIDTokenAsLoggedInUser(ctx context.Context, r Request) (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	userToken, err := loggedInUserToken()
	if err != nil {
		return "", err
	}
	defer userToken.Close()
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("get executable: %w", err)
	}

	stdout, stderr, err := runAsUser(ctx, userToken, executable, []string{
		"entra-device-token",
		"--tenant-id", r.TenantID,
		"--client-id", r.ClientID,
		"--redirect-uri", r.RedirectURI,
		"--nonce", r.Nonce,
	})
	if err != nil {
		return "", fmt.Errorf("run entra-device-token: %w: %s", err, lastLine(string(stderr)))
	}
	token, err := tokenFromOutput(string(stdout), string(stderr))
	if err != nil {
		return "", err
	}

	// Checked here, as SYSTEM, because the user controls the child process.
	join, err := aadJoin()
	if err != nil {
		return "", err
	}
	if err := checkJoinedDeviceID(token, join); err != nil {
		return "", err
	}
	return token, nil
}

// maxChildOutput bounds what orbit keeps of the child's output, which the user controls.
const maxChildOutput = 64 << 10

// runAsUser runs executable as the user of token, in that user's session, and returns its stdout
// and stderr. os/exec can't set the desktop, and a child started in another session without
// one can fail to initialize.
func runAsUser(ctx context.Context, token windows.Token, executable string, args []string) (stdout, stderr []byte, err error) {
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	var outR, outW, errR, errW windows.Handle
	if err := windows.CreatePipe(&outR, &outW, &sa, 0); err != nil {
		return nil, nil, fmt.Errorf("create stdout pipe: %w", err)
	}
	if err := windows.CreatePipe(&errR, &errW, &sa, 0); err != nil {
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		return nil, nil, fmt.Errorf("create stderr pipe: %w", err)
	}
	outFile := os.NewFile(uintptr(outR), "stdout")
	defer outFile.Close()
	errFile := os.NewFile(uintptr(errR), "stderr")
	defer errFile.Close()
	// The parent must close its write ends, or reading never reaches EOF.
	writeEnds := []windows.Handle{outW, errW}
	writeEndsOpen := true
	closeWriteEnds := func() {
		if writeEndsOpen {
			writeEndsOpen = false
			_ = windows.CloseHandle(outW)
			_ = windows.CloseHandle(errW)
		}
	}
	defer closeWriteEnds()

	// Only the write ends are inherited, not every inheritable handle orbit has open.
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, nil, fmt.Errorf("create attribute list: %w", err)
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&writeEnds[0]), uintptr(len(writeEnds))*unsafe.Sizeof(writeEnds[0])); err != nil {
		return nil, nil, fmt.Errorf("set inherited handles: %w", err)
	}

	var env *uint16
	if err := windows.CreateEnvironmentBlock(&env, token, false); err != nil {
		return nil, nil, fmt.Errorf("create user environment: %w", err)
	}
	defer func() { _ = windows.DestroyEnvironmentBlock(env) }()

	app, err := windows.UTF16PtrFromString(executable)
	if err != nil {
		return nil, nil, fmt.Errorf("encode executable: %w", err)
	}
	cmdLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{executable}, args...)))
	if err != nil {
		return nil, nil, fmt.Errorf("encode command line: %w", err)
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES | windows.STARTF_USESHOWWINDOW
	si.ShowWindow = windows.SW_HIDE
	si.StdOutput = outW
	si.StdErr = errW
	si.Desktop = windows.StringToUTF16Ptr(`winsta0\default`)
	var pi windows.ProcessInformation
	err = windows.CreateProcessAsUser(token, app, cmdLine, nil, nil, true,
		windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW|windows.EXTENDED_STARTUPINFO_PRESENT,
		env, nil, &si.StartupInfo, &pi)
	closeWriteEnds()
	if err != nil {
		return nil, nil, fmt.Errorf("create process as user: %w", err)
	}
	defer windows.CloseHandle(pi.Process) //nolint:errcheck
	_ = windows.CloseHandle(pi.Thread)

	var outBuf, errBuf bytes.Buffer
	var wg sync.WaitGroup
	for _, p := range []struct {
		dst *bytes.Buffer
		src *os.File
	}{{&outBuf, outFile}, {&errBuf, errFile}} {
		wg.Go(func() {
			_, _ = io.Copy(p.dst, io.LimitReader(p.src, maxChildOutput))
			// Keep draining, so a child writing more doesn't block.
			_, _ = io.Copy(io.Discard, p.src)
		})
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		_ = windows.TerminateProcess(pi.Process, 1)
		return nil, nil, ctx.Err()
	}

	// The child can close its output and keep running, so keep honoring ctx until it exits.
	for {
		event, err := windows.WaitForSingleObject(pi.Process, 100)
		if err != nil {
			return nil, nil, fmt.Errorf("wait for process: %w", err)
		}
		if event == windows.WAIT_OBJECT_0 {
			break
		}
		if ctx.Err() != nil {
			_ = windows.TerminateProcess(pi.Process, 1)
			return nil, nil, ctx.Err()
		}
	}
	var code uint32
	if err := windows.GetExitCodeProcess(pi.Process, &code); err != nil {
		return nil, nil, fmt.Errorf("get exit code: %w", err)
	}
	if code != 0 {
		return outBuf.Bytes(), errBuf.Bytes(), fmt.Errorf("exit code %d", code)
	}
	return outBuf.Bytes(), errBuf.Bytes(), nil
}

// authorize sends the authorize request with the PRT SSO cookies of the user running this
// process. It runs in the entra-device-token command, as the logged-in user.
func authorize(ctx context.Context, authorizeURL string) (*authorizeResponse, error) {
	u, err := url.Parse(authorizeURL)
	if err != nil {
		return nil, errors.New("invalid authorize URL")
	}
	return authorizeWithCookies(ctx, fleethttp.NewTransport(), authorizeURL, u.Query().Get("redirect_uri"), currentUserPRTCookies)
}

// currentUserPRTCookies returns the Cookie header with this process's user's PRT SSO cookies for
// uri.
func currentUserPRTCookies(_ context.Context, uri string) (string, error) {
	// COM is initialized per thread, so keep this goroutine on one.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// S_FALSE (COM already initialized on the thread) is returned as an error.
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && !errors.Is(err, syscall.Errno(windows.S_FALSE)) {
		return "", fmt.Errorf("initialize COM: %w", err)
	}
	defer windows.CoUninitialize()

	mgr, err := newCookieInfoManager()
	if err != nil {
		return "", err
	}
	defer mgr.release()
	cookies, err := mgr.cookiesForURI(uri)
	if err != nil {
		return "", err
	}
	return cookieHeader(cookies), nil
}

// loggedInUserToken returns the token of the user at the console, or of another active session
// (e.g. on Azure Virtual Desktop).
func loggedInUserToken() (windows.Token, error) {
	var sessions *windows.WTS_SESSION_INFO
	var count uint32
	if err := windows.WTSEnumerateSessions(0, 0, 1, &sessions, &count); err != nil {
		return 0, fmt.Errorf("enumerate sessions: %w", err)
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(sessions)))

	console := windows.WTSGetActiveConsoleSessionId()
	ids := make([]uint32, 0, count)
	for _, s := range unsafe.Slice(sessions, count) {
		if s.State != windows.WTSActive {
			continue
		}
		if s.SessionID == console {
			ids = append([]uint32{s.SessionID}, ids...)
		} else {
			ids = append(ids, s.SessionID)
		}
	}
	for _, id := range ids {
		var token windows.Token
		if err := windows.WTSQueryUserToken(id, &token); err == nil {
			return token, nil
		}
	}
	return 0, ErrNoUserLoggedIn
}

type comObject struct {
	vtbl *[4]uintptr // IUnknown, then GetCookieInfoForUri
}

type cookieInfoManager struct{ obj *comObject }

func newCookieInfoManager() (*cookieInfoManager, error) {
	var obj *comObject
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidCookieInfoManager)), 0, windows.CLSCTX_INPROC_SERVER,
		uintptr(unsafe.Pointer(&iidCookieInfoManager)), uintptr(unsafe.Pointer(&obj)))
	if uint32(hr) != 0 || obj == nil {
		return nil, fmt.Errorf("create cookie info manager: HRESULT 0x%08X", uint32(hr))
	}
	return &cookieInfoManager{obj: obj}, nil
}

func (m *cookieInfoManager) release() {
	_, _, _ = syscall.SyscallN(m.obj.vtbl[2], uintptr(unsafe.Pointer(m.obj)))
}

// proofOfPossessionCookieInfo is ProofOfPossessionCookieInfo from proofofpossessioncookieinfo.h.
type proofOfPossessionCookieInfo struct {
	name      *uint16
	data      *uint16
	flags     uint32
	p3pHeader *uint16
}

func (m *cookieInfoManager) cookiesForURI(uri string) ([]cookieInfo, error) {
	uriPtr, err := windows.UTF16PtrFromString(uri)
	if err != nil {
		return nil, fmt.Errorf("encode URI: %w", err)
	}
	var count uint32
	var infos *proofOfPossessionCookieInfo
	hr, _, _ := syscall.SyscallN(m.obj.vtbl[3], uintptr(unsafe.Pointer(m.obj)),
		uintptr(unsafe.Pointer(uriPtr)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&infos)))
	if uint32(hr) != 0 {
		return nil, fmt.Errorf("get cookie info: HRESULT 0x%08X", uint32(hr))
	}
	if infos == nil {
		return nil, nil
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(infos))
	cookies := make([]cookieInfo, 0, count)
	for _, info := range unsafe.Slice(infos, count) {
		cookies = append(cookies, cookieInfo{
			name: windows.UTF16PtrToString(info.name),
			data: windows.UTF16PtrToString(info.data),
		})
		windows.CoTaskMemFree(unsafe.Pointer(info.name))
		windows.CoTaskMemFree(unsafe.Pointer(info.data))
		windows.CoTaskMemFree(unsafe.Pointer(info.p3pHeader))
	}
	return cookies, nil
}

// dsregJoinInfo is the start of DSREG_JOIN_INFO from lmjoin.h.
type dsregJoinInfo struct {
	joinType         uint32
	pJoinCertificate uintptr
	pszDeviceID      *uint16
	pszIdpDomain     *uint16
	pszTenantID      *uint16
}

// aadJoin returns the device ID and tenant the device is Entra joined with, or a zero value if it
// isn't joined.
func aadJoin() (aadJoinInfo, error) {
	var info *dsregJoinInfo
	// A device that is only registered returns S_FALSE, a success code, with no join information.
	if hr, _, _ := procNetGetAadJoinInformation.Call(0, uintptr(unsafe.Pointer(&info))); int32(hr) < 0 {
		return aadJoinInfo{}, fmt.Errorf("get Entra join information: HRESULT 0x%08X", uint32(hr))
	}
	if info == nil {
		return aadJoinInfo{}, nil
	}
	defer func() { _, _, _ = procNetFreeAadJoinInformation.Call(uintptr(unsafe.Pointer(info))) }()
	if info.joinType != dsregDeviceJoin {
		return aadJoinInfo{}, nil
	}
	return aadJoinInfo{
		deviceID: windows.UTF16PtrToString(info.pszDeviceID),
		tenantID: windows.UTF16PtrToString(info.pszTenantID),
	}, nil
}
