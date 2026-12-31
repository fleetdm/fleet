//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package zerotouch

import (
	"errors"
	"fmt"
	"io"
	"unicode/utf16"
	"unsafe"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/orbit/pkg/zerotouch/unattend"
	"github.com/rs/zerolog/log"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	modadvapi32 = windows.NewLazySystemDLL("advapi32.dll")
	modnetapi32 = windows.NewLazySystemDLL("netapi32.dll")
	moduserenv  = windows.NewLazySystemDLL("userenv.dll")

	procLogonUserW              = modadvapi32.NewProc("LogonUserW")
	procLsaOpenPolicy           = modadvapi32.NewProc("LsaOpenPolicy")
	procLsaAddAccountRights     = modadvapi32.NewProc("LsaAddAccountRights")
	procLsaRemoveAccountRights  = modadvapi32.NewProc("LsaRemoveAccountRights")
	procLsaClose                = modadvapi32.NewProc("LsaClose")
	procLsaQueryInformation     = modadvapi32.NewProc("LsaQueryInformationPolicy")
	procLsaFreeMemory           = modadvapi32.NewProc("LsaFreeMemory")
	procNetUserAdd              = modnetapi32.NewProc("NetUserAdd")
	procNetUserSetInfo          = modnetapi32.NewProc("NetUserSetInfo")
	procNetUserDel              = modnetapi32.NewProc("NetUserDel")
	procNetLocalGroupAddMembers = modnetapi32.NewProc("NetLocalGroupAddMembers")
	procLoadUserProfileW        = moduserenv.NewProc("LoadUserProfileW")
	procUnloadUserProfile       = moduserenv.NewProc("UnloadUserProfile")
	procDeleteProfileW          = moduserenv.NewProc("DeleteProfileW")
)

const (
	ufScript           = 0x1
	ufAccountDisable   = 0x2
	ufDontExpirePasswd = 0x10000

	nerrSuccess      = 0
	nerrUserNotFound = 2221
	nerrUserExists   = 2224
	errMemberInAlias = 1378

	logon32LogonBatch    = 4
	logon32ProviderDflt  = 0
	batchLogonRight      = "SeBatchLogonRight"
	piNoUI               = 1
	userPrivUser         = 1
	specialAccountsKey   = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList`
	profileListKeyPrefix = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\`
)

// userInfo1 mirrors USER_INFO_1 (lmaccess.h).
type userInfo1 struct {
	name, password    *uint16
	passwordAge, priv uint32
	homeDir, comment  *uint16
	flags             uint32
	scriptPath        *uint16
}

// userInfo20 mirrors USER_INFO_20 (lmaccess.h).
type userInfo20 struct {
	name, fullName, comment *uint16
	flags, userID           uint32
}

func utf16Ptr(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		// Only fixed names and generated passwords are passed here; none contains a NUL.
		panic(err)
	}
	return p
}

// localAccountExists reports whether a local account exists.
func localAccountExists(name string) (bool, error) {
	var buf *byte
	err := windows.NetUserGetInfo(nil, utf16Ptr(name), 1, &buf)
	if err == nil {
		_ = windows.NetApiBufferFree(buf)
		return true, nil
	}
	if errors.Is(err, windows.Errno(nerrUserNotFound)) {
		return false, nil
	}
	return false, err
}

// isOwnAccount reports whether the existing local account has the description Fleet gives it.
func isOwnAccount(name, comment string) (bool, error) {
	var buf *byte
	if err := windows.NetUserGetInfo(nil, utf16Ptr(name), 1, &buf); err != nil {
		return false, fmt.Errorf("NetUserGetInfo %s: %w", name, err)
	}
	defer func() { _ = windows.NetApiBufferFree(buf) }()
	c := (*userInfo1)(unsafe.Pointer(buf)).comment
	return c != nil && windows.UTF16PtrToString(c) == comment, nil
}

func setPassword(name, password string) error {
	pw := struct{ password *uint16 }{utf16Ptr(password)}
	if r, _, _ := procNetUserSetInfo.Call(0, uintptr(unsafe.Pointer(utf16Ptr(name))), 1003, uintptr(unsafe.Pointer(&pw)), 0); r != 0 {
		return fmt.Errorf("NetUserSetInfo(1003): %d", r)
	}
	return nil
}

// machineSID returns the SID of the device's local accounts' domain, from the LSA.
func machineSID() (string, error) {
	var attrs [48]byte // LSA_OBJECT_ATTRIBUTES, zeroed except its length
	*(*uint32)(unsafe.Pointer(&attrs[0])) = uint32(len(attrs))
	var policy uintptr
	const policyViewLocalInformation = 0x1
	st, _, _ := procLsaOpenPolicy.Call(0, uintptr(unsafe.Pointer(&attrs)), policyViewLocalInformation, uintptr(unsafe.Pointer(&policy)))
	if st != 0 {
		return "", fmt.Errorf("LsaOpenPolicy: 0x%x", st)
	}
	defer procLsaClose.Call(policy) //nolint:errcheck
	const policyAccountDomainInformation = 5
	var info *struct {
		name lsaUnicodeString
		sid  *windows.SID
	}
	if st, _, _ := procLsaQueryInformation.Call(policy, policyAccountDomainInformation, uintptr(unsafe.Pointer(&info))); st != 0 {
		return "", fmt.Errorf("LsaQueryInformationPolicy: 0x%x", st)
	}
	defer procLsaFreeMemory.Call(uintptr(unsafe.Pointer(info))) //nolint:errcheck
	if info == nil || info.sid == nil {
		return "", errors.New("no account domain SID")
	}
	return info.sid.String(), nil
}

// keptUser reports whether a profile on the device belongs to an account someone can sign in with (see keptProfile). With
// logAll it logs the counts even when nothing was kept.
func keptUser(logAll bool) (bool, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList`,
		registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return false, fmt.Errorf("open the profile list: %w", err)
	}
	defer k.Close()
	sids, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return false, fmt.Errorf("read the profile list: %w", err)
	}
	machine, err := machineSID()
	if err != nil {
		return false, fmt.Errorf("get the machine SID: %w", err)
	}
	var kept, skipped int
	for _, sid := range sids {
		// SIDs identify the device, so they're logged at debug level only.
		k, err := keptProfile(sid, machine, localAccountBySID)
		if err != nil {
			skipped++
			log.Debug().Err(err).Str("sid", sid).Msg("windows zero-touch: user profile check failed, skipping it")
			continue
		}
		if k {
			kept++
		}
		log.Debug().Str("sid", sid).Str("machine_sid", machine).Bool("kept", k).Msg("windows zero-touch: user profile")
	}
	switch {
	case skipped > 0:
		log.Warn().Int("profiles", len(sids)).Int("kept", kept).Int("skipped", skipped).
			Msg("windows zero-touch: checked user profiles, some couldn't be checked")
	case logAll || kept > 0:
		log.Info().Int("profiles", len(sids)).Int("kept", kept).Msg("windows zero-touch: checked user profiles")
	}
	return kept > 0, nil
}

// signInAccountExists reports whether someone could sign in to Windows without zero-touch: with a local account (see
// signInAccount), with an Entra ID or domain account that signed in here before, or on a device joined to either.
func signInAccountExists() (bool, error) {
	const (
		filterNormalAccount = 0x2
		maxPreferredLength  = 0xFFFFFFFF
	)
	var resume uint32
	for {
		var buf *byte
		var read, total uint32
		err := windows.NetUserEnum(nil, 20, filterNormalAccount, &buf, maxPreferredLength, &read, &total, &resume)
		if err != nil && !errors.Is(err, windows.ERROR_MORE_DATA) {
			return false, fmt.Errorf("NetUserEnum: %w", err)
		}
		var found bool
		if buf != nil {
			for _, u := range unsafe.Slice((*userInfo20)(unsafe.Pointer(buf)), read) {
				found = found || signInAccount(windows.UTF16PtrToString(u.name), u.userID, u.flags&ufAccountDisable == 0)
			}
			_ = windows.NetApiBufferFree(buf)
		}
		if found {
			return true, nil
		}
		if err == nil {
			break
		}
	}
	if joined, err := joinedToDirectory(); err != nil || joined {
		return joined, err
	}
	return keptUser(false)
}

// joinedToDirectory reports whether the device is joined to a domain or to Entra ID, whose accounts can sign in at Windows' own
// sign-in screen. Fleet's zero-touch flow never joins a device: this is in case something Fleet doesn't control did.
func joinedToDirectory() (bool, error) {
	var name *uint16
	var status uint32
	if err := windows.NetGetJoinInformation(nil, &name, &status); err != nil {
		return false, fmt.Errorf("NetGetJoinInformation: %w", err)
	}
	_ = windows.NetApiBufferFree((*byte)(unsafe.Pointer(name)))
	if status == windows.NetSetupDomainName {
		return true, nil
	}
	// Windows keeps one subkey per Entra ID join.
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\CloudDomainJoin\JoinInfo`,
		registry.ENUMERATE_SUB_KEYS)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("open the Entra ID join information: %w", err)
	}
	defer k.Close()
	joins, err := k.ReadSubKeyNames(1)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read the Entra ID join information: %w", err)
	}
	return len(joins) > 0, nil
}

// localAccountBySID returns a local account's name, "" if it's gone, and whether it's enabled.
func localAccountBySID(s string) (string, bool, error) {
	sid, err := windows.StringToSid(s)
	if err != nil {
		return "", false, fmt.Errorf("parse %s: %w", s, err)
	}
	name, _, _, err := sid.LookupAccount("")
	if errors.Is(err, windows.ERROR_NONE_MAPPED) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("look up %s: %w", s, err)
	}
	enabled, err := localAccountEnabled(name)
	return name, enabled, err
}

// localAccountEnabled reports whether a local account exists and is enabled.
func localAccountEnabled(name string) (bool, error) {
	var buf *byte
	if err := windows.NetUserGetInfo(nil, utf16Ptr(name), 1, &buf); err != nil {
		if errors.Is(err, windows.Errno(nerrUserNotFound)) {
			return false, nil
		}
		return false, fmt.Errorf("NetUserGetInfo %s: %w", name, err)
	}
	defer func() { _ = windows.NetApiBufferFree(buf) }()
	return (*userInfo1)(unsafe.Pointer(buf)).flags&ufAccountDisable == 0, nil
}

// ensureViewAccount creates the view's account, or resets its password if fleetd created it before. The account is a member of Users,
// hidden from the sign-in screen, and can only log on as a batch job: not at the console, over RDP or over the network.
func ensureViewAccount(password string) error {
	// Windows refuses password policies from MDM while a standard user can't change their password, so this one can.
	flags := uint32(ufScript | ufDontExpirePasswd)
	info := userInfo1{
		name: utf16Ptr(ViewAccountName), password: utf16Ptr(password), priv: userPrivUser,
		comment: utf16Ptr(constant.WindowsSignInViewAccountComment), flags: flags,
	}
	switch r, _, _ := procNetUserAdd.Call(0, 1, uintptr(unsafe.Pointer(&info)), 0); r {
	case nerrSuccess:
		log.Info().Msg("windows zero-touch: view account created")
	case nerrUserExists:
		ours, err := isOwnAccount(ViewAccountName, constant.WindowsSignInViewAccountComment)
		if err != nil {
			return err
		}
		if !ours {
			return fmt.Errorf("a local account named %s exists and fleetd didn't create it", ViewAccountName)
		}
		if err := setPassword(ViewAccountName, password); err != nil {
			return err
		}
		// This also enables it again.
		fl := struct{ flags uint32 }{flags}
		if r, _, _ := procNetUserSetInfo.Call(0, uintptr(unsafe.Pointer(utf16Ptr(ViewAccountName))), 1008, uintptr(unsafe.Pointer(&fl)), 0); r != 0 {
			return fmt.Errorf("NetUserSetInfo(1008): %d", r)
		}
	default:
		return fmt.Errorf("NetUserAdd: %d", r)
	}

	usersSID, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		return err
	}
	usersGroup, _, _, err := usersSID.LookupAccount("")
	if err != nil {
		return fmt.Errorf("look up Users group: %w", err)
	}
	member := struct{ domainAndName *uint16 }{utf16Ptr(ViewAccountName)}
	if r, _, _ := procNetLocalGroupAddMembers.Call(0, uintptr(unsafe.Pointer(utf16Ptr(usersGroup))), 3, uintptr(unsafe.Pointer(&member)), 1); r != 0 && r != errMemberInAlias {
		return fmt.Errorf("add view account to Users: %d", r)
	}

	if err := hideFromSignInScreen(ViewAccountName); err != nil {
		return err
	}

	sid, _, _, err := windows.LookupSID("", ViewAccountName)
	if err != nil {
		return fmt.Errorf("look up view account: %w", err)
	}
	return restrictLogonRights(sid)
}

type lsaUnicodeString struct {
	length, maxLength uint16
	buffer            *uint16
}

func newLsaUnicodeString(s string) lsaUnicodeString {
	n := uint16(len(utf16.Encode([]rune(s))) * 2)
	return lsaUnicodeString{n, n + 2, utf16Ptr(s)}
}

// restrictLogonRights denies the account every interactive way in. The broker logs it on as a batch job.
func restrictLogonRights(sid *windows.SID) error {
	return changeAccountRights(sid, true,
		"SeDenyRemoteInteractiveLogonRight", "SeDenyNetworkLogonRight", "SeDenyInteractiveLogonRight", batchLogonRight)
}

// changeAccountRights gives an account rights in the local security policy, or takes them from it.
func changeAccountRights(sid *windows.SID, grant bool, names ...string) error {
	var attrs [48]byte // LSA_OBJECT_ATTRIBUTES, zeroed except its length
	*(*uint32)(unsafe.Pointer(&attrs[0])) = uint32(len(attrs))
	var policy uintptr
	const policyAllAccess = 0x00F0FFF
	if st, _, _ := procLsaOpenPolicy.Call(0, uintptr(unsafe.Pointer(&attrs)), policyAllAccess, uintptr(unsafe.Pointer(&policy))); st != 0 {
		return fmt.Errorf("LsaOpenPolicy: 0x%x", st)
	}
	defer procLsaClose.Call(policy) //nolint:errcheck
	rights := make([]lsaUnicodeString, len(names))
	for i, n := range names {
		rights[i] = newLsaUnicodeString(n)
	}
	if !grant {
		st, _, _ := procLsaRemoveAccountRights.Call(
			policy, uintptr(unsafe.Pointer(sid)), 0, uintptr(unsafe.Pointer(&rights[0])), uintptr(len(rights)))
		if st != 0 {
			return fmt.Errorf("LsaRemoveAccountRights: 0x%x", st)
		}
		return nil
	}
	if st, _, _ := procLsaAddAccountRights.Call(policy, uintptr(unsafe.Pointer(sid)), uintptr(unsafe.Pointer(&rights[0])), uintptr(len(rights))); st != 0 {
		return fmt.Errorf("LsaAddAccountRights: 0x%x", st)
	}
	return nil
}

func logonViewAccount(password string) (windows.Token, error) {
	return logonAsBatchJob(ViewAccountName, password)
}

// logonAsBatchJob logs a local account on without a session or a desktop.
func logonAsBatchJob(name, password string) (windows.Token, error) {
	var t windows.Token
	r, _, e := procLogonUserW.Call(uintptr(unsafe.Pointer(utf16Ptr(name))), uintptr(unsafe.Pointer(utf16Ptr("."))),
		uintptr(unsafe.Pointer(utf16Ptr(password))), logon32LogonBatch, logon32ProviderDflt, uintptr(unsafe.Pointer(&t)))
	if r == 0 {
		return 0, fmt.Errorf("LogonUser: %w", e)
	}
	return t, nil
}

// logonSetupAccountAsBatchJob holds the batch logon right only for the logon: an image may take that right from Administrators.
func logonSetupAccountAsBatchJob(password string) (windows.Token, error) {
	sid, _, _, err := windows.LookupSID("", SetupAccountName)
	if err != nil {
		return 0, fmt.Errorf("look up %s: %w", SetupAccountName, err)
	}
	if err := changeAccountRights(sid, true, batchLogonRight); err != nil {
		return 0, err
	}
	defer func() {
		if err := changeAccountRights(sid, false, batchLogonRight); err != nil {
			log.Error().Err(err).Msg("windows zero-touch: take the batch logon right from the setup account")
		}
	}()
	return logonAsBatchJob(SetupAccountName, password)
}

type profileInfo struct {
	size, flags                                                uint32
	userName, profilePath, defaultPath, serverName, policyPath *uint16
	profile                                                    windows.Handle
}

func loadViewProfile(t windows.Token) (windows.Handle, error) {
	pi := profileInfo{flags: piNoUI, userName: utf16Ptr(ViewAccountName)}
	pi.size = uint32(unsafe.Sizeof(pi))
	if r, _, e := procLoadUserProfileW.Call(uintptr(t), uintptr(unsafe.Pointer(&pi))); r == 0 {
		return 0, fmt.Errorf("LoadUserProfile: %w", e)
	}
	return pi.profile, nil
}

func unloadViewProfile(t windows.Token, profile windows.Handle) {
	if r, _, e := procUnloadUserProfile.Call(uintptr(t), uintptr(profile)); r == 0 {
		log.Error().Err(e).Msg("windows zero-touch: unload the view account's profile")
	}
}

// prepareViewAccount creates the account and its profile, so the sign-in screen doesn't wait for Windows to build one.
func prepareViewAccount() error {
	enablePrivileges("SeBackupPrivilege", "SeRestorePrivilege")
	password, err := unattend.NewPassword()
	if err != nil {
		return err
	}
	if err := ensureViewAccount(password); err != nil {
		return err
	}
	t, err := logonViewAccount(password)
	if err != nil {
		return err
	}
	defer t.Close()
	profile, err := loadViewProfile(t)
	if err != nil {
		return err
	}
	unloadViewProfile(t, profile)
	return nil
}

// deleteViewAccount deletes the view's account, its profile and its hiding entry.
func deleteViewAccount() error {
	return deleteOwnAccount(ViewAccountName, constant.WindowsSignInViewAccountComment)
}

// hideFromSignInScreen keeps a local account off Windows' sign-in screen. deleteOwnAccount removes the entry.
func hideFromSignInScreen(name string) error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, specialAccountsKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("hide %s: %w", name, err)
	}
	defer k.Close()
	if err := k.SetDWordValue(name, 0); err != nil {
		return fmt.Errorf("hide %s: %w", name, err)
	}
	return nil
}

// changeSetupAccountPassword sets a random password on the account from unattend.xml that nobody knows. It reports false
// if there's no such account yet, or the account with its name isn't the one from unattend.xml.
func changeSetupAccountPassword() (bool, error) {
	_, changed, err := newSetupAccountPassword()
	return changed, err
}

// newSetupAccountPassword is changeSetupAccountPassword for a caller that logs the account on: it also returns the password.
func newSetupAccountPassword() (string, bool, error) {
	exists, err := localAccountExists(SetupAccountName)
	if err != nil || !exists {
		return "", false, err
	}
	ours, err := isOwnAccount(SetupAccountName, SetupAccountDescription)
	if err != nil || !ours {
		return "", false, err
	}
	// Nobody signs in with this account. MDM enrollment as this account works without the entry, so a failure is only logged.
	if err := hideFromSignInScreen(SetupAccountName); err != nil {
		log.Error().Err(err).Msg("windows zero-touch: hide the setup account")
	}
	password, err := unattend.NewPassword()
	if err != nil {
		return "", false, err
	}
	if err := setPassword(SetupAccountName, password); err != nil {
		return "", false, err
	}
	return password, true, nil
}

// deleteOwnAccount deletes a local account Fleet created, its profile and its hiding entry. A missing account is fine, and
// an account of the same name with another description is left alone.
func deleteOwnAccount(name, comment string) error {
	exists, err := localAccountExists(name)
	if err != nil {
		return err
	}
	if exists {
		ours, err := isOwnAccount(name, comment)
		if err != nil {
			return err
		}
		if !ours {
			log.Info().Str("account", name).Msg("windows zero-touch: leaving a local account fleetd didn't create")
			return nil
		}
		enablePrivileges("SeBackupPrivilege", "SeRestorePrivilege")
		sid, _, _, err := windows.LookupSID("", name)
		if err != nil {
			return fmt.Errorf("look up %s: %w", name, err)
		}
		// The account goes only once its profile is gone: afterwards nothing tells which profile was its.
		switch pk, err := registry.OpenKey(registry.LOCAL_MACHINE, profileListKeyPrefix+sid.String(), registry.QUERY_VALUE); {
		case err == nil:
			pk.Close()
			if r, _, e := procDeleteProfileW.Call(uintptr(unsafe.Pointer(utf16Ptr(sid.String()))), 0, 0); r == 0 {
				return fmt.Errorf("DeleteProfile %s: %w", name, e)
			}
		case !errors.Is(err, registry.ErrNotExist):
			return fmt.Errorf("look up profile of %s: %w", name, err)
		}
		if r, _, _ := procNetUserDel.Call(0, uintptr(unsafe.Pointer(utf16Ptr(name)))); r != 0 && r != nerrUserNotFound {
			return fmt.Errorf("NetUserDel %s: %d", name, r)
		}
		log.Info().Str("account", name).Msg("windows zero-touch: deleted local account")
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, specialAccountsKey, registry.SET_VALUE)
	switch {
	case errors.Is(err, registry.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("open hidden accounts: %w", err)
	}
	defer k.Close()
	if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("remove hiding entry of %s: %w", name, err)
	}
	return nil
}

func enablePrivileges(names ...string) {
	var t windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &t); err != nil {
		return
	}
	defer t.Close()
	for _, n := range names {
		var luid windows.LUID
		if windows.LookupPrivilegeValue(nil, utf16Ptr(n), &luid) != nil {
			continue
		}
		tp := windows.Tokenprivileges{PrivilegeCount: 1}
		tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
		_ = windows.AdjustTokenPrivileges(t, false, &tp, 0, nil, nil)
	}
}
