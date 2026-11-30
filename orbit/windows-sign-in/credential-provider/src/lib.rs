//! Fleet's credential provider for Windows zero-touch setup: one tile on the Windows sign-in screen, logon only.
//!
//! fleetd writes `sign-in.json` next to this DLL. Until its phase is "ready", the tile shows a status text and no
//! password fields, so nobody signs in before setup finishes. When it's ready, the end user chooses a password; the
//! provider creates their local account (named by fleetd from their IdP account) and hands Windows the credentials.
//!
//! The same class is a credential provider filter: while setup runs, LogonUI offers no other provider, so the sign-in
//! screen has no "Other user" tile and no other way past it. Once the phase is "done" (or fleetd unregistered the class),
//! the sign-in screen is normal Windows again.
//!
//! LogonUI calls everything on its UI thread (apartment model), so state lives in thread-locals and RefCells.
#![allow(non_snake_case)]

use serde::{Deserialize, Serialize};
use std::cell::RefCell;
use std::ffi::c_void;
use std::io::Write;
use std::path::PathBuf;
use windows::Win32::Foundation::*;
use windows::Win32::Graphics::Gdi::HBITMAP;
use windows::Win32::NetworkManagement::NetManagement::*;
use windows::Win32::Security::Authentication::Identity::*;
use windows::Win32::System::Com::*;
use windows::Win32::System::LibraryLoader::{
    GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS, GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, GetModuleFileNameW, GetModuleHandleExW,
};
use windows::Win32::System::Registry::{HKEY_LOCAL_MACHINE, RRF_RT_REG_DWORD, RRF_RT_REG_SZ, RegGetValueW};
use windows::Win32::System::WindowsProgramming::GetComputerNameW;
use windows::Win32::UI::Shell::*;
use windows::Win32::UI::WindowsAndMessaging::{GetSystemMetrics, KillTimer, SM_CLEANBOOT, SetTimer};
use windows_core::{BOOL, GUID, HRESULT, IUnknown, IUnknownImpl, Interface, PCWSTR, PSTR, PWSTR, Ref, implement};

/// The class of the provider and its filter. fleetd registers this CLSID (orbit/pkg/zerotouch).
pub const CLSID_FLEET_SIGN_IN: GUID = GUID::from_u128(0x1432f3c6_8a31_4495_b9cb_18ff99ebc971);

const STATE_FILE: &str = "sign-in.json";
const ACCOUNT_FILE: &str = "account.json";
const LOG_FILE: &str = "credential-provider.log";

const FID_TITLE: u32 = 0;
const FID_STATUS: u32 = 1;
const FID_PASSWORD: u32 = 2;
const FID_CONFIRM: u32 = 3;
const FID_SUBMIT: u32 = 4;
const FIELD_COUNT: u32 = 5;

const TITLE: &str = "Set up this computer";
const MAX_USERNAME_LEN: usize = 20;

// Windows error codes from NetUserAdd and NetUserSetInfo (lmerr.h).
const NERR_USER_EXISTS: u32 = 2224;
const NERR_PASSWORD_TOO_SHORT: u32 = 2245;
const ERROR_PASSWORD_RESTRICTION: u32 = 1325;

/// The directory this DLL was loaded from, where fleetd keeps the files it shares with it.
fn own_dir() -> Option<PathBuf> {
    let mut module = HMODULE::default();
    let address = own_dir as *const () as *const u16;
    unsafe {
        GetModuleHandleExW(
            GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS | GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
            PCWSTR(address),
            &mut module,
        )
        .ok()?;
    }
    let mut buf = vec![0u16; 1024];
    let n = unsafe { GetModuleFileNameW(Some(module), &mut buf) } as usize;
    if n == 0 || n >= buf.len() {
        return None;
    }
    PathBuf::from(String::from_utf16_lossy(&buf[..n])).parent().map(PathBuf::from)
}

fn shared_file(name: &str) -> Option<PathBuf> {
    own_dir().map(|d| d.join(name))
}

/// Logs what happens at the sign-in screen for support. Never passwords.
fn log(msg: &str) {
    if let Some(path) = shared_file(LOG_FILE)
        && let Ok(mut f) = std::fs::OpenOptions::new().create(true).append(true).open(path)
    {
        let secs = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_secs())
            .unwrap_or(0);
        let _ = writeln!(f, "{secs} {msg}");
    }
}

fn wide(s: &str) -> Vec<u16> {
    s.encode_utf16().chain(std::iter::once(0)).collect()
}

fn co_str(s: &str) -> windows_core::Result<PWSTR> {
    let w = wide(s);
    unsafe { SHStrDupW(PCWSTR(w.as_ptr())) }
}

#[derive(Deserialize, Default, Clone, PartialEq, Debug)]
#[serde(default)]
struct State {
    phase: String,
    status: String,
    name: String,
    username: String,
}

impl State {
    /// fleetd's sign-in state. A missing or unreadable file keeps the gate up.
    fn read() -> State {
        shared_file(STATE_FILE)
            .and_then(|p| std::fs::read(p).ok())
            .and_then(|b| serde_json::from_slice(&b).ok())
            .unwrap_or_default()
    }

    fn ready(&self) -> bool {
        self.phase == "ready" && valid_username(&self.username)
    }

    fn done(&self) -> bool {
        self.phase == "done"
    }

    fn status_text(&self) -> String {
        if self.done() {
            // Setup was canceled while this tile was shown: LogonUI offers the other sign-in options again only once it
            // enumerates providers again.
            "This computer's setup was canceled. Restart it to sign in.".to_string()
        } else if self.ready() {
            let who = if self.name.is_empty() { &self.username } else { &self.name };
            format!("Welcome, {who}. Choose a password for this computer.")
        } else if self.status.is_empty() {
            "Getting this computer ready. This can take a few minutes.".to_string()
        } else {
            self.status.clone()
        }
    }
}

/// fleetd names the account; this only guards against a malformed state file.
fn valid_username(name: &str) -> bool {
    !name.is_empty()
        && name.len() <= MAX_USERNAME_LEN
        && !name.ends_with('.')
        && name
            .chars()
            .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == '.' || c == '-' || c == '_')
}

#[derive(Serialize, Deserialize, Default)]
struct CreatedAccount {
    username: String,
}

/// The account this provider created, if any: the only existing account whose password it may set.
fn created_account() -> Option<String> {
    let b = std::fs::read(shared_file(ACCOUNT_FILE)?).ok()?;
    serde_json::from_slice::<CreatedAccount>(&b).ok().map(|a| a.username)
}

// The credential LogonUI currently advises, so the UI-thread timer can update its fields.
struct Live {
    events: ICredentialProviderCredentialEvents,
    cred: ICredentialProviderCredential,
    timer: usize,
}

thread_local! {
    static LIVE: RefCell<Option<Live>> = const { RefCell::new(None) };
    static SHOWN: RefCell<State> = RefCell::new(State::default());
}

fn field_visibility(ready: bool) -> CREDENTIAL_PROVIDER_FIELD_STATE {
    if ready { CPFS_DISPLAY_IN_SELECTED_TILE } else { CPFS_HIDDEN }
}

/// The advised credential and its events, copied out so no RefCell borrow is held while LogonUI is called: it may call
/// back into this provider (UnAdvise, GetFieldState) before returning.
fn live_events() -> Option<(ICredentialProviderCredentialEvents, ICredentialProviderCredential)> {
    LIVE.with(|l| l.try_borrow().ok()?.as_ref().map(|live| (live.events.clone(), live.cred.clone())))
}

// Runs on LogonUI's UI thread through its message loop (a thread timer, no window).
unsafe extern "system" fn on_timer(_: HWND, _: u32, _: usize, _: u32) {
    let _ = std::panic::catch_unwind(|| {
        let now = State::read();
        if SHOWN.with(|s| *s.borrow() == now) {
            return;
        }
        let was_ready = SHOWN.with(|s| s.borrow().ready());
        let ready = now.ready();
        let text = wide(&now.status_text());
        log(&format!("state: phase {}", now.phase));
        // Updated first: LogonUI reads the fields back through GetFieldState while it handles the events.
        SHOWN.with(|s| *s.borrow_mut() = now);
        if let Some((events, cred)) = live_events() {
            unsafe {
                let _ = events.SetFieldString(&cred, FID_STATUS, PCWSTR(text.as_ptr()));
                if ready != was_ready {
                    for id in [FID_PASSWORD, FID_CONFIRM, FID_SUBMIT] {
                        let _ = events.SetFieldState(&cred, id, field_visibility(ready));
                    }
                    if ready {
                        let _ = events.SetFieldInteractiveState(&cred, FID_PASSWORD, CPFIS_FOCUSED);
                    }
                }
            }
        }
    });
}

/// Overwrites a password before it's dropped or replaced, so it doesn't linger in freed memory.
fn wipe(s: &mut String) {
    unsafe { s.as_bytes_mut().fill(0) };
    s.clear();
}

#[implement(ICredentialProviderCredential)]
struct Credential {
    password: RefCell<String>,
    confirm: RefCell<String>,
}

impl Credential {
    fn clear_passwords(&self) {
        for field in [&self.password, &self.confirm] {
            if let Ok(mut s) = field.try_borrow_mut() {
                wipe(&mut s);
            }
        }
    }

    /// Empties both password boxes on screen too, after a refused attempt: LogonUI only reports a box that changes, so
    /// a box left showing text would no longer match what the provider has.
    fn clear_password_fields(&self) {
        self.clear_passwords();
        if let Some((events, cred)) = live_events() {
            let empty = wide("");
            unsafe {
                for id in [FID_PASSWORD, FID_CONFIRM] {
                    let _ = events.SetFieldString(&cred, id, PCWSTR(empty.as_ptr()));
                }
                let _ = events.SetFieldInteractiveState(&cred, FID_PASSWORD, CPFIS_FOCUSED);
            }
        }
    }
}

fn password_error(rc: u32) -> String {
    match rc {
        NERR_PASSWORD_TOO_SHORT | ERROR_PASSWORD_RESTRICTION => {
            "This password doesn't meet this computer's password rules. Try a longer or more complex one.".into()
        }
        _ => format!("Couldn't set up your account (error {rc}). Try again, or contact your IT team."),
    }
}

/// Creates the end user's account, or sets the password of the account this provider created before (a sign-in that
/// failed after the account was created). Any other existing account is refused: fleetd picked a free name.
fn create_account(username: &str, fullname: &str, password: &str) -> Result<(), String> {
    let name = wide(username);
    let pass = Zeroed(wide(password));
    let info = USER_INFO_1 {
        usri1_name: PWSTR(name.as_ptr() as *mut u16),
        usri1_password: PWSTR(pass.0.as_ptr() as *mut u16),
        usri1_password_age: 0,
        usri1_priv: USER_PRIV_USER,
        usri1_home_dir: PWSTR::null(),
        usri1_comment: PWSTR::null(),
        usri1_flags: UF_SCRIPT | UF_DONT_EXPIRE_PASSWD,
        usri1_script_path: PWSTR::null(),
    };
    let rc = unsafe { NetUserAdd(PCWSTR::null(), 1, &info as *const _ as *const u8, None) };
    match rc {
        0 => {
            // Without the record a retry would refuse this account as someone else's, so an unrecorded account goes.
            let saved = serde_json::to_vec(&CreatedAccount {
                username: username.to_string(),
            })
            .ok()
            .zip(shared_file(ACCOUNT_FILE))
            .is_some_and(|(record, path)| std::fs::write(path, record).is_ok());
            if !saved {
                unsafe { NetUserDel(PCWSTR::null(), PCWSTR(name.as_ptr())) };
                log(&format!("couldn't record account {username}, removed it"));
                return Err("Couldn't set up your account. Try again, or contact your IT team.".into());
            }
            log(&format!("account created: {username}"));
        }
        NERR_USER_EXISTS if created_account().as_deref() == Some(username) => {
            let pw = USER_INFO_1003 {
                usri1003_password: PWSTR(pass.0.as_ptr() as *mut u16),
            };
            let rc = unsafe { NetUserSetInfo(PCWSTR::null(), PCWSTR(name.as_ptr()), 1003, &pw as *const _ as *const u8, None) };
            if rc != 0 {
                return Err(password_error(rc));
            }
            log(&format!("account password set again: {username}"));
        }
        NERR_USER_EXISTS => {
            log(&format!("refusing to use existing account {username}"));
            return Err("An account with this name already exists on this computer. Contact your IT team.".into());
        }
        rc => return Err(password_error(rc)),
    }
    if !fullname.is_empty() {
        let full = wide(fullname);
        let fi = USER_INFO_1011 {
            usri1011_full_name: PWSTR(full.as_ptr() as *mut u16),
        };
        unsafe { NetUserSetInfo(PCWSTR::null(), PCWSTR(name.as_ptr()), 1011, &fi as *const _ as *const u8, None) };
    }
    Ok(())
}

/// A UTF-16 password buffer that's overwritten when dropped.
struct Zeroed(Vec<u16>);

impl Drop for Zeroed {
    fn drop(&mut self) {
        self.0.fill(0);
    }
}

fn computer_name() -> Vec<u16> {
    let mut buf = [0u16; 64];
    let mut n = buf.len() as u32;
    unsafe {
        let _ = GetComputerNameW(Some(PWSTR(buf.as_mut_ptr())), &mut n);
    }
    buf[..n as usize].to_vec()
}

// KERB_INTERACTIVE_UNLOCK_LOGON packed into one CoTaskMem buffer: the struct, then the strings, each Buffer field holding
// the string's offset from the start of the buffer (what LogonUI and LSA expect from a credential provider).
unsafe fn kerb_pack(domain: &[u16], user: &[u16], pass: &[u16]) -> (*mut u8, u32) {
    let head = std::mem::size_of::<KERB_INTERACTIVE_UNLOCK_LOGON>();
    let total = head + 2 * (domain.len() + user.len() + pass.len());
    let buf = unsafe { CoTaskMemAlloc(total) } as *mut u8;
    if buf.is_null() {
        return (std::ptr::null_mut(), 0);
    }
    unsafe { std::ptr::write_bytes(buf, 0, total) };
    let mut off = head;
    let mut put = |s: &[u16]| -> LSA_UNICODE_STRING {
        let bytes = 2 * s.len();
        unsafe { std::ptr::copy_nonoverlapping(s.as_ptr() as *const u8, buf.add(off), bytes) };
        let us = LSA_UNICODE_STRING {
            Length: bytes as u16,
            MaximumLength: bytes as u16,
            Buffer: PWSTR(off as *mut u16),
        };
        off += bytes;
        us
    };
    let logon = KERB_INTERACTIVE_UNLOCK_LOGON {
        Logon: KERB_INTERACTIVE_LOGON {
            MessageType: KerbInteractiveLogon,
            LogonDomainName: put(domain),
            UserName: put(user),
            Password: put(pass),
        },
        LogonId: LUID::default(),
    };
    unsafe { std::ptr::write_unaligned(buf as *mut KERB_INTERACTIVE_UNLOCK_LOGON, logon) };
    (buf, total as u32)
}

fn negotiate_package() -> Result<u32, String> {
    unsafe {
        let mut h = HANDLE::default();
        let st = LsaConnectUntrusted(&mut h);
        if st.is_err() {
            return Err(format!("LsaConnectUntrusted: {:#x}", st.0));
        }
        let mut name = *b"Negotiate\0";
        let ls = LSA_STRING {
            Length: 9,
            MaximumLength: 10,
            Buffer: PSTR(name.as_mut_ptr()),
        };
        let mut pkg = 0u32;
        let st = LsaLookupAuthenticationPackage(h, &ls, &mut pkg);
        let _ = LsaDeregisterLogonProcess(h);
        if st.is_err() {
            return Err(format!("LsaLookupAuthenticationPackage: {:#x}", st.0));
        }
        Ok(pkg)
    }
}

impl ICredentialProviderCredential_Impl for Credential_Impl {
    fn Advise(&self, pcpce: Ref<ICredentialProviderCredentialEvents>) -> windows_core::Result<()> {
        let events = pcpce.ok()?.clone();
        let cred: ICredentialProviderCredential = self.to_interface();
        // The timer is the tile's only way to learn that setup finished; without it the tile would never show the password
        // fields. Failing tells LogonUI to drop this credential and ask again.
        let timer = unsafe { SetTimer(None, 0, 1000, Some(on_timer)) };
        if timer == 0 {
            log("couldn't start the state timer");
            return Err(windows_core::Error::from_thread());
        }
        LIVE.with(|l| *l.borrow_mut() = Some(Live { events, cred, timer }));
        Ok(())
    }

    fn UnAdvise(&self) -> windows_core::Result<()> {
        LIVE.with(|l| {
            if let Some(live) = l.borrow_mut().take() {
                unsafe {
                    let _ = KillTimer(None, live.timer);
                }
            }
        });
        Ok(())
    }

    fn SetSelected(&self) -> windows_core::Result<BOOL> {
        Ok(BOOL(0))
    }

    fn SetDeselected(&self) -> windows_core::Result<()> {
        self.clear_passwords();
        Ok(())
    }

    fn GetFieldState(
        &self,
        id: u32,
        pcpfs: *mut CREDENTIAL_PROVIDER_FIELD_STATE,
        pcpfis: *mut CREDENTIAL_PROVIDER_FIELD_INTERACTIVE_STATE,
    ) -> windows_core::Result<()> {
        let ready = SHOWN.with(|s| s.borrow().ready());
        let (fs, fis) = match id {
            FID_TITLE => (CPFS_DISPLAY_IN_BOTH, CPFIS_NONE),
            FID_STATUS => (CPFS_DISPLAY_IN_SELECTED_TILE, CPFIS_NONE),
            FID_PASSWORD => (field_visibility(ready), if ready { CPFIS_FOCUSED } else { CPFIS_NONE }),
            FID_CONFIRM | FID_SUBMIT => (field_visibility(ready), CPFIS_NONE),
            _ => return Err(E_INVALIDARG.into()),
        };
        unsafe {
            *pcpfs = fs;
            *pcpfis = fis;
        }
        Ok(())
    }

    fn GetStringValue(&self, id: u32) -> windows_core::Result<PWSTR> {
        match id {
            FID_TITLE => co_str(TITLE),
            FID_STATUS => co_str(&SHOWN.with(|s| s.borrow().status_text())),
            // LogonUI keeps what's typed; handing passwords back would only make more copies.
            FID_PASSWORD | FID_CONFIRM => co_str(""),
            _ => Err(E_INVALIDARG.into()),
        }
    }

    fn GetBitmapValue(&self, _: u32) -> windows_core::Result<HBITMAP> {
        Err(E_NOTIMPL.into())
    }

    fn GetCheckboxValue(&self, _: u32, _: *mut BOOL, _: *mut PWSTR) -> windows_core::Result<()> {
        Err(E_NOTIMPL.into())
    }

    fn GetSubmitButtonValue(&self, id: u32) -> windows_core::Result<u32> {
        if id == FID_SUBMIT {
            Ok(FID_CONFIRM)
        } else {
            Err(E_INVALIDARG.into())
        }
    }

    fn GetComboBoxValueCount(&self, _: u32, _: *mut u32, _: *mut u32) -> windows_core::Result<()> {
        Err(E_NOTIMPL.into())
    }

    fn GetComboBoxValueAt(&self, _: u32, _: u32) -> windows_core::Result<PWSTR> {
        Err(E_NOTIMPL.into())
    }

    fn SetStringValue(&self, id: u32, psz: &PCWSTR) -> windows_core::Result<()> {
        let field = match id {
            FID_PASSWORD => &self.password,
            FID_CONFIRM => &self.confirm,
            _ => return Err(E_INVALIDARG.into()),
        };
        let v = if psz.is_null() {
            String::new()
        } else {
            unsafe { psz.to_string() }.unwrap_or_default()
        };
        let mut s = field.try_borrow_mut().map_err(|_| windows_core::Error::from(E_UNEXPECTED))?;
        wipe(&mut s);
        *s = v;
        Ok(())
    }

    fn SetCheckboxValue(&self, _: u32, _: BOOL) -> windows_core::Result<()> {
        Err(E_NOTIMPL.into())
    }

    fn SetComboBoxSelectedValue(&self, _: u32, _: u32) -> windows_core::Result<()> {
        Err(E_NOTIMPL.into())
    }

    fn CommandLinkClicked(&self, _: u32) -> windows_core::Result<()> {
        Err(E_NOTIMPL.into())
    }

    fn GetSerialization(
        &self,
        pcpgsr: *mut CREDENTIAL_PROVIDER_GET_SERIALIZATION_RESPONSE,
        pcpcs: *mut CREDENTIAL_PROVIDER_CREDENTIAL_SERIALIZATION,
        ppszoptionalstatustext: *mut PWSTR,
        pcpsioptionalstatusicon: *mut CREDENTIAL_PROVIDER_STATUS_ICON,
    ) -> windows_core::Result<()> {
        let fail = |msg: &str| -> windows_core::Result<()> {
            unsafe {
                *pcpgsr = CPGSR_NO_CREDENTIAL_NOT_FINISHED;
                if !ppszoptionalstatustext.is_null() {
                    *ppszoptionalstatustext = co_str(msg).unwrap_or(PWSTR::null());
                }
                if !pcpsioptionalstatusicon.is_null() {
                    *pcpsioptionalstatusicon = CPSI_ERROR;
                }
            }
            Ok(())
        };
        let result = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| -> Result<(), String> {
            // Read again: the state the tile showed may be older than fleetd's.
            let state = State::read();
            if !state.ready() {
                return Err("Setup isn't finished yet.".into());
            }
            let password = self.password.try_borrow().map_err(|_| "Try again.".to_string())?;
            let confirm = self.confirm.try_borrow().map_err(|_| "Try again.".to_string())?;
            if password.is_empty() {
                return Err("Choose a password.".into());
            }
            if *password != *confirm {
                return Err("The passwords don't match.".into());
            }
            create_account(&state.username, &state.name, &password)?;
            let pkg = negotiate_package()?;
            let domain = computer_name();
            let user: Vec<u16> = state.username.encode_utf16().collect();
            let mut pass: Vec<u16> = password.encode_utf16().collect();
            let (buf, len) = unsafe { kerb_pack(&domain, &user, &pass) };
            pass.fill(0);
            if buf.is_null() {
                return Err("Out of memory.".into());
            }
            unsafe {
                (*pcpcs).ulAuthenticationPackage = pkg;
                (*pcpcs).clsidCredentialProvider = CLSID_FLEET_SIGN_IN;
                (*pcpcs).cbSerialization = len;
                (*pcpcs).rgbSerialization = buf;
                *pcpgsr = CPGSR_RETURN_CREDENTIAL_FINISHED;
            }
            Ok(())
        }));
        match result {
            Ok(Ok(())) => {
                self.clear_passwords();
                log("signing the end user in");
                Ok(())
            }
            Ok(Err(msg)) => {
                self.clear_password_fields();
                log(&format!("sign-in refused: {msg}"));
                fail(&msg)
            }
            Err(_) => {
                self.clear_password_fields();
                fail("Something went wrong. Try again.")
            }
        }
    }

    fn ReportResult(
        &self,
        ntsstatus: NTSTATUS,
        ntssubstatus: NTSTATUS,
        ppszoptionalstatustext: *mut PWSTR,
        pcpsioptionalstatusicon: *mut CREDENTIAL_PROVIDER_STATUS_ICON,
    ) -> windows_core::Result<()> {
        log(&format!("sign-in result {:#x}/{:#x}", ntsstatus.0, ntssubstatus.0));
        // No status of its own: LogonUI shows Windows' message for a failed sign-in.
        unsafe {
            if !ppszoptionalstatustext.is_null() {
                *ppszoptionalstatustext = PWSTR::null();
            }
            if !pcpsioptionalstatusicon.is_null() {
                *pcpsioptionalstatusicon = CPSI_NONE;
            }
        }
        Ok(())
    }
}

#[implement(ICredentialProvider)]
struct Provider {
    credential: RefCell<Option<ICredentialProviderCredential>>,
}

impl ICredentialProvider_Impl for Provider_Impl {
    fn SetUsageScenario(&self, cpus: CREDENTIAL_PROVIDER_USAGE_SCENARIO, _: u32) -> windows_core::Result<()> {
        // LogonUI reads field text before it advises the credential, so the first state is loaded here.
        let state = State::read();
        let offered = cpus == CPUS_LOGON && !state.done();
        SHOWN.with(|s| *s.borrow_mut() = state);
        if offered { Ok(()) } else { Err(E_NOTIMPL.into()) }
    }

    fn SetSerialization(&self, _: *const CREDENTIAL_PROVIDER_CREDENTIAL_SERIALIZATION) -> windows_core::Result<()> {
        Err(E_NOTIMPL.into())
    }

    fn Advise(&self, _: Ref<ICredentialProviderEvents>, _: usize) -> windows_core::Result<()> {
        Ok(())
    }

    fn UnAdvise(&self) -> windows_core::Result<()> {
        Ok(())
    }

    fn GetFieldDescriptorCount(&self) -> windows_core::Result<u32> {
        Ok(FIELD_COUNT)
    }

    fn GetFieldDescriptorAt(&self, index: u32) -> windows_core::Result<*mut CREDENTIAL_PROVIDER_FIELD_DESCRIPTOR> {
        let (cpft, label) = match index {
            FID_TITLE => (CPFT_LARGE_TEXT, TITLE),
            FID_STATUS => (CPFT_SMALL_TEXT, "Status"),
            FID_PASSWORD => (CPFT_PASSWORD_TEXT, "New password"),
            FID_CONFIRM => (CPFT_PASSWORD_TEXT, "Confirm password"),
            FID_SUBMIT => (CPFT_SUBMIT_BUTTON, "Submit"),
            _ => return Err(E_INVALIDARG.into()),
        };
        unsafe {
            let p =
                CoTaskMemAlloc(std::mem::size_of::<CREDENTIAL_PROVIDER_FIELD_DESCRIPTOR>()) as *mut CREDENTIAL_PROVIDER_FIELD_DESCRIPTOR;
            if p.is_null() {
                return Err(E_OUTOFMEMORY.into());
            }
            p.write(CREDENTIAL_PROVIDER_FIELD_DESCRIPTOR {
                dwFieldID: index,
                cpft,
                pszLabel: co_str(label)?,
                guidFieldType: GUID::zeroed(),
            });
            Ok(p)
        }
    }

    fn GetCredentialCount(&self, pdwcount: *mut u32, pdwdefault: *mut u32, pbautologonwithdefault: *mut BOOL) -> windows_core::Result<()> {
        unsafe {
            *pdwcount = 1;
            *pdwdefault = 0;
            *pbautologonwithdefault = BOOL(0);
        }
        Ok(())
    }

    fn GetCredentialAt(&self, index: u32) -> windows_core::Result<ICredentialProviderCredential> {
        if index != 0 {
            return Err(E_INVALIDARG.into());
        }
        let mut slot = self.credential.borrow_mut();
        if slot.is_none() {
            *slot = Some(
                Credential {
                    password: RefCell::new(String::new()),
                    confirm: RefCell::new(String::new()),
                }
                .into(),
            );
        }
        Ok(slot.as_ref().unwrap().clone())
    }
}

/// Windows' image state, which reaches IMAGE_STATE_COMPLETE when OOBE finishes.
fn image_state() -> String {
    let (key, value) = (wide(r"SOFTWARE\Microsoft\Windows\CurrentVersion\Setup\State"), wide("ImageState"));
    let mut buf = [0u16; 128];
    let mut size = std::mem::size_of_val(&buf) as u32;
    let rc = unsafe {
        RegGetValueW(
            HKEY_LOCAL_MACHINE,
            PCWSTR(key.as_ptr()),
            PCWSTR(value.as_ptr()),
            RRF_RT_REG_SZ,
            None,
            Some(buf.as_mut_ptr() as *mut c_void),
            Some(&mut size),
        )
    };
    if rc != ERROR_SUCCESS {
        return String::new();
    }
    let len = (size as usize / 2).saturating_sub(1).min(buf.len());
    String::from_utf16_lossy(&buf[..len])
}

/// The end user's Windows setup is in progress (same rule as fleetd's ImageStateInSetup).
fn image_state_in_setup(state: &str) -> bool {
    state == "IMAGE_STATE_GENERALIZE_RESEAL_TO_OOBE" || state == "IMAGE_STATE_SPECIALIZE_RESEAL_TO_OOBE"
}

/// Windows setup (OOBE included) is still running: its own sign-ins must keep every provider. The OOBEInProgress and
/// SystemSetupInProgress flags are 0 while Windows 11 shows its OOBE pages, so the image state decides first.
fn setup_in_progress() -> bool {
    if image_state_in_setup(&image_state()) {
        return true;
    }
    ["SystemSetupInProgress", "OOBEInProgress"].iter().any(|name| {
        let (key, value) = (wide(r"SYSTEM\Setup"), wide(name));
        let mut data: u32 = 0;
        let mut size = std::mem::size_of::<u32>() as u32;
        let rc = unsafe {
            RegGetValueW(
                HKEY_LOCAL_MACHINE,
                PCWSTR(key.as_ptr()),
                PCWSTR(value.as_ptr()),
                RRF_RT_REG_DWORD,
                None,
                Some(&mut data as *mut u32 as *mut c_void),
                Some(&mut size),
            )
        };
        rc == ERROR_SUCCESS && data != 0
    })
}

#[implement(ICredentialProviderFilter)]
struct Filter;

impl ICredentialProviderFilter_Impl for Filter_Impl {
    fn Filter(
        &self,
        cpus: CREDENTIAL_PROVIDER_USAGE_SCENARIO,
        _: u32,
        rgclsidproviders: *const GUID,
        rgballow: *mut BOOL,
        cproviders: u32,
    ) -> windows_core::Result<()> {
        let providers: &[GUID] = if rgclsidproviders.is_null() || rgballow.is_null() {
            &[]
        } else {
            unsafe { std::slice::from_raw_parts(rgclsidproviders, cproviders as usize) }
        };
        // Only the sign-in screen, and only between the end of Windows setup and the end of zero-touch setup. If Fleet's
        // own provider isn't offered (its registration is incomplete), hiding the others would leave no tile at all. Safe
        // Mode stays a way in for IT.
        let safe_mode = unsafe { GetSystemMetrics(SM_CLEANBOOT) } != 0;
        let gate =
            cpus == CPUS_LOGON && providers.contains(&CLSID_FLEET_SIGN_IN) && !safe_mode && !setup_in_progress() && !State::read().done();
        let mut hidden = 0;
        if gate {
            for (i, clsid) in providers.iter().enumerate() {
                unsafe {
                    if *clsid != CLSID_FLEET_SIGN_IN && (*rgballow.add(i)).as_bool() {
                        *rgballow.add(i) = BOOL(0);
                        hidden += 1;
                    }
                }
            }
        }
        log(&format!("filter: scenario {} providers {} hidden {}", cpus.0, cproviders, hidden));
        Ok(())
    }

    fn UpdateRemoteCredential(
        &self,
        _: *const CREDENTIAL_PROVIDER_CREDENTIAL_SERIALIZATION,
        _: *mut CREDENTIAL_PROVIDER_CREDENTIAL_SERIALIZATION,
    ) -> windows_core::Result<()> {
        Err(E_NOTIMPL.into())
    }
}

#[implement(IClassFactory)]
struct Factory;

impl IClassFactory_Impl for Factory_Impl {
    fn CreateInstance(&self, outer: Ref<IUnknown>, riid: *const GUID, ppv: *mut *mut c_void) -> windows_core::Result<()> {
        unsafe { *ppv = std::ptr::null_mut() };
        if outer.is_some() {
            return Err(CLASS_E_NOAGGREGATION.into());
        }
        if unsafe { *riid } == ICredentialProviderFilter::IID {
            let filter: ICredentialProviderFilter = Filter.into();
            return unsafe { filter.query(riid, ppv).ok() };
        }
        let provider: ICredentialProvider = Provider {
            credential: RefCell::new(None),
        }
        .into();
        unsafe { provider.query(riid, ppv).ok() }
    }

    fn LockServer(&self, _: BOOL) -> windows_core::Result<()> {
        Ok(())
    }
}

/// # Safety
/// Called by COM with valid pointers.
#[unsafe(no_mangle)]
pub unsafe extern "system" fn DllGetClassObject(rclsid: *const GUID, riid: *const GUID, ppv: *mut *mut c_void) -> HRESULT {
    unsafe {
        if ppv.is_null() || rclsid.is_null() || riid.is_null() {
            return E_INVALIDARG;
        }
        *ppv = std::ptr::null_mut();
        if *rclsid != CLSID_FLEET_SIGN_IN {
            return CLASS_E_CLASSNOTAVAILABLE;
        }
        let factory: IClassFactory = Factory.into();
        factory.query(riid, ppv)
    }
}

/// LogonUI may ask to unload; the provider keeps no state that makes that unsafe, but its timer callback must stay
/// loaded while LogonUI runs, so it stays.
#[unsafe(no_mangle)]
pub extern "system" fn DllCanUnloadNow() -> HRESULT {
    S_FALSE
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn usernames() {
        for ok in ["jane.doe", "bob", "a_b-c.1", "averyveryverylonguse"] {
            assert!(valid_username(ok), "{ok}");
        }
        for bad in ["", "Jane", "jane doe", "name.", "averyveryverylongusername", "../x", "a\\b", "ü"] {
            assert!(!valid_username(bad), "{bad}");
        }
    }

    #[test]
    fn ready_needs_a_valid_username() {
        let ready = State {
            phase: "ready".into(),
            username: "jane.doe".into(),
            ..Default::default()
        };
        assert!(ready.ready());
        let malformed = State {
            phase: "ready".into(),
            username: "Administrator".into(),
            ..Default::default()
        };
        assert!(!malformed.ready());
        assert!(
            !State {
                phase: "setup".into(),
                username: "jane.doe".into(),
                ..Default::default()
            }
            .ready()
        );
    }

    #[test]
    fn status_texts() {
        assert_eq!(
            State {
                phase: "ready".into(),
                username: "jane.doe".into(),
                name: "Jane Doe".into(),
                ..Default::default()
            }
            .status_text(),
            "Welcome, Jane Doe. Choose a password for this computer."
        );
        assert_eq!(
            State {
                phase: "ready".into(),
                username: "jane.doe".into(),
                ..Default::default()
            }
            .status_text(),
            "Welcome, jane.doe. Choose a password for this computer."
        );
        assert_eq!(
            State::default().status_text(),
            "Getting this computer ready. This can take a few minutes."
        );
        assert_eq!(
            State {
                phase: "setup".into(),
                status: "Setting up.".into(),
                ..Default::default()
            }
            .status_text(),
            "Setting up."
        );
        assert_eq!(
            State {
                phase: "done".into(),
                ..Default::default()
            }
            .status_text(),
            "This computer's setup was canceled. Restart it to sign in."
        );
    }

    #[test]
    fn image_states() {
        assert!(image_state_in_setup("IMAGE_STATE_SPECIALIZE_RESEAL_TO_OOBE"));
        assert!(!image_state_in_setup("IMAGE_STATE_COMPLETE"));
        assert!(!image_state_in_setup("IMAGE_STATE_SPECIALIZE_RESEAL_TO_AUDIT"));
        assert!(!image_state_in_setup(""));
    }

    #[test]
    fn password_errors() {
        assert!(password_error(NERR_PASSWORD_TOO_SHORT).contains("password rules"));
        assert!(password_error(5).contains("error 5"));
    }
}
