//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package entratoken

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"golang.org/x/sys/windows"
)

var (
	modole32                      = windows.NewLazySystemDLL("ole32.dll")
	procCoCreateInstance          = modole32.NewProc("CoCreateInstance")
	modadvapi32                   = windows.NewLazySystemDLL("advapi32.dll")
	procImpersonateLoggedOnUser   = modadvapi32.NewProc("ImpersonateLoggedOnUser")
	modnetapi32                   = windows.NewLazySystemDLL("netapi32.dll")
	procNetGetAadJoinInformation  = modnetapi32.NewProc("NetGetAadJoinInformation")
	procNetFreeAadJoinInformation = modnetapi32.NewProc("NetFreeAadJoinInformation")

	// ProofOfPossessionCookieInfoManager, which returns the PRT SSO cookies for a URL.
	clsidCookieInfoManager = windows.GUID{Data1: 0xA9927F85, Data2: 0xA304, Data3: 0x4390, Data4: [8]byte{0x8B, 0x23, 0xA7, 0x5F, 0x1C, 0x66, 0x86, 0x00}}
	iidCookieInfoManager   = windows.GUID{Data1: 0xCDAECE56, Data2: 0x4EDF, Data3: 0x43DF, Data4: [8]byte{0xB1, 0x13, 0x88, 0xE4, 0x55, 0x6F, 0xA1, 0xBB}}
)

const dsregDeviceJoin = 1

// GetIDTokenAsLoggedInUser gets the token with the PRT SSO cookies of the user logged in to
// Windows. Orbit runs as SYSTEM, whose own cookies lack the user's refresh token.
func GetIDTokenAsLoggedInUser(ctx context.Context, r Request) (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	client := fleethttp.NewClient(fleethttp.WithFollowRedir(false), fleethttp.WithTimeout(15*time.Second))
	token, err := getIDToken(ctx, r, func(ctx context.Context, authorizeURL string) (*authorizeResponse, error) {
		return authorizeWithCookies(ctx, client, authorizeURL, r.RedirectURI, userPRTCookies)
	})
	if err != nil {
		return "", err
	}
	join, err := aadJoin()
	if err != nil {
		return "", err
	}
	if err := checkJoinedDeviceID(token, join); err != nil {
		return "", err
	}
	return token, nil
}

// prtCookieMu keeps one impersonating call at a time.
var prtCookieMu sync.Mutex

// userPRTCookies returns the Cookie header with the logged-in user's PRT SSO cookies for uri.
func userPRTCookies(ctx context.Context, uri string) (string, error) {
	// A call stuck in COM keeps the lock, so later calls fail here instead of each parking a thread.
	if !prtCookieMu.TryLock() {
		return "", errors.New("a previous PRT SSO cookie request is still running")
	}
	type result struct {
		cookie string
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		// The thread is never unlocked, so Go ends it with the goroutine instead of reusing a
		// thread that may still be impersonating the user.
		defer prtCookieMu.Unlock()
		runtime.LockOSThread()
		cookie, err := userPRTCookiesOnThread(uri)
		ch <- result{cookie, err}
	}()
	select {
	case res := <-ch:
		return res.cookie, res.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func userPRTCookiesOnThread(uri string) (string, error) {
	// S_FALSE (COM already initialized on the thread) is returned as an error.
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && !errors.Is(err, syscall.Errno(windows.S_FALSE)) {
		return "", fmt.Errorf("initialize COM: %w", err)
	}
	defer windows.CoUninitialize()

	userToken, err := loggedInUserToken()
	if err != nil {
		return "", err
	}
	defer userToken.Close()

	// Create the object before impersonating, so a COM registration in the user's registry hive
	// can't load the user's code into this SYSTEM process.
	mgr, err := newCookieInfoManager()
	if err != nil {
		return "", err
	}
	defer mgr.release()

	if r, _, err := procImpersonateLoggedOnUser.Call(uintptr(userToken)); r == 0 {
		return "", fmt.Errorf("impersonate logged-in user: %w", err)
	}
	cookies, err := mgr.cookiesForURI(uri)
	if revertErr := windows.RevertToSelf(); revertErr != nil {
		return "", fmt.Errorf("revert impersonation: %w", revertErr)
	}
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
	if hr != 0 || obj == nil {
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
	if hr != 0 {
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
	if hr, _, _ := procNetGetAadJoinInformation.Call(0, uintptr(unsafe.Pointer(&info))); hr != 0 {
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
