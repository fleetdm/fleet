//! Fleet's credential provider for Windows zero-touch setup: one tile on the Windows sign-in screen, logon only.
//!
//! fleetd writes `sign-in.json` next to this DLL. Until its phase is "ready", the tile shows a status text and no
//! password fields, so nobody signs in before setup finishes. When it's ready, the end user chooses a password; the
//! provider creates their local account (named by fleetd from their IdP account) and hands Windows the credentials.
//!
//! The same class is a credential provider filter: while setup runs, LogonUI offers no other provider, so the sign-in
//! screen has no "Other user" tile and no other way past it. Once the phase is "done", `sign-in.json` is gone, fleetd
//! unregistered the class, or the end user already has a password, the sign-in screen is normal Windows again.
//!
//! LogonUI calls everything on its UI thread (apartment model), so state lives in thread-locals and RefCells.
#![allow(non_snake_case)]

use serde::{Deserialize, Serialize};
use std::cell::{Cell, RefCell};
use std::ffi::c_void;
use std::io::Write;
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, Ordering};
use windows::Win32::Foundation::*;
use windows::Win32::Graphics::Gdi::HBITMAP;
use windows::Win32::NetworkManagement::NetManagement::*;
use windows::Win32::Security::Authentication::Identity::*;
use windows::Win32::Security::Credentials::STATUS_LOGON_TYPE_NOT_GRANTED;
use windows::Win32::Security::{
    CreateWellKnownSid, GetLengthSid, IsValidSid, LookupAccountSidW, PSID, SECURITY_MAX_SID_SIZE, SID_NAME_USE, WinBuiltinUsersSid,
};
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
/// Windows' own password provider.
const CLSID_WINDOWS_PASSWORD: GUID = GUID::from_u128(0x60b78e88_ead8_445c_9cfd_0b87f74ea6cd);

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
const ERROR_MEMBER_IN_ALIAS: u32 = 1378;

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
    /// fleetd's sign-in state. fleetd writes the file before it registers this class, so a missing file means there's no
    /// setup to hold for and the sign-in screen opens. A file that's there but can't be read keeps the gate up: fleetd
    /// replacing it can make a read fail for a moment.
    fn read() -> State {
        shared_file(STATE_FILE).map(|p| State::read_from(&p)).unwrap_or_default()
    }

    fn read_from(path: &std::path::Path) -> State {
        match std::fs::read(path) {
            Ok(b) => serde_json::from_slice(&b).unwrap_or_default(),
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => State {
                phase: "done".into(),
                ..Default::default()
            },
            Err(_) => State::default(),
        }
    }

    fn ready(&self) -> bool {
        self.phase == "ready" && valid_username(&self.username)
    }

    fn done(&self) -> bool {
        self.phase == "done"
    }

    fn status_text(&self) -> String {
        if self.done() {
            // Setup ended while this tile was shown: LogonUI offers the other sign-in options again only once it
            // enumerates providers again. fleetd's status says why, when it has one.
            if self.status.is_empty() {
                "This computer's setup was canceled. Restart it to sign in.".to_string()
            } else {
                self.status.clone()
            }
        } else if self.ready() {
            let who = if self.name.is_empty() { &self.username } else { &self.name };
            format!("Welcome, {who}. Choose a password for this computer.")
        } else if self.phase == "ready" {
            // No usable account name: the password step can't start.
            "Setup couldn't finish. Contact your IT team.".to_string()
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

/// What Windows records about an account's sign-ins. A sign-in it refuses for a right the account doesn't have counts too.
#[derive(Serialize, Deserialize, Default, Clone, Copy, Debug, PartialEq, Eq)]
struct SignIns {
    last: u32,
    count: u32,
}

#[derive(Serialize, Deserialize, Default)]
struct CreatedAccount {
    username: String,
    /// The account's SID, in hex: another account given the same name later isn't this one.
    #[serde(default)]
    sid: String,
    /// Set before Windows gets the password, and cleared only if Windows refuses the sign-in. While it's set, the password is
    /// the end user's. A record without it doesn't parse.
    submitted: bool,
    /// The account's sign-ins once Windows refused the last one, as on a host locked in Fleet. Zero if none was refused.
    #[serde(default)]
    refused: SignIns,
}

/// The account this provider created, if any.
fn created_account() -> Option<CreatedAccount> {
    let b = std::fs::read(shared_file(ACCOUNT_FILE)?).ok()?;
    serde_json::from_slice(&b).ok()
}

fn save_created_account(account: &CreatedAccount) -> bool {
    let Some((record, path)) = serde_json::to_vec(account).ok().zip(shared_file(ACCOUNT_FILE)) else {
        return false;
    };
    let saved = replace_file(&path, &record);
    if let Err(e) = &saved {
        log(&format!("couldn't save {ACCOUNT_FILE}: {e}"));
    }
    saved.is_ok()
}

/// Replaces a file so that a power loss leaves the old content or the new one, and the new one once this returned.
fn replace_file(path: &std::path::Path, content: &[u8]) -> std::io::Result<()> {
    // Another sign-in screen, as over RDP, saves through its own file.
    let tmp = path.with_extension(format!("{}.tmp", std::process::id()));
    let replace = || {
        let mut f = std::fs::File::create(&tmp)?;
        f.write_all(content)?;
        f.sync_all()?;
        let mut tries = 0;
        // A process that has the old file open can block this for a moment.
        while let Err(e) = std::fs::rename(&tmp, path) {
            tries += 1;
            if tries == 5 {
                return Err(e);
            }
            std::thread::sleep(std::time::Duration::from_millis(50));
        }
        // The new name is flushed too: without this the old content could come back.
        f.sync_all()
    };
    let replaced = replace();
    if replaced.is_err() {
        let _ = std::fs::remove_file(&tmp);
    }
    replaced
}

/// The only existing account whose password this provider may set: the one it created, unless Windows has its password.
/// `account` is the existing account's SID and sign-ins. Any sign-in since the refused one closes it too.
fn may_set_password(record: Option<&CreatedAccount>, username: &str, account: Option<(&str, SignIns)>) -> bool {
    record.is_some_and(|a| {
        a.username == username
            && !a.submitted
            && !a.sid.is_empty()
            && account.is_some_and(|(sid, sign_ins)| sid == a.sid && sign_ins == a.refused)
    })
}

/// The account's SID in hex and its sign-ins; None if it can't be read.
fn existing_account(username: &str) -> Option<(String, SignIns)> {
    let name = wide(username);
    let read = |level: u32| -> Option<*mut u8> {
        let mut buf: *mut u8 = std::ptr::null_mut();
        let rc = unsafe { NetUserGetInfo(PCWSTR::null(), PCWSTR(name.as_ptr()), level, &mut buf) };
        (rc == 0 && !buf.is_null()).then_some(buf)
    };
    let buf = read(23)?;
    let sid = unsafe {
        let psid = (*(buf as *const USER_INFO_23)).usri23_user_sid;
        let sid = (!psid.is_invalid() && IsValidSid(psid).as_bool()).then(|| {
            std::slice::from_raw_parts(psid.0 as *const u8, GetLengthSid(psid) as usize)
                .iter()
                .map(|b| format!("{b:02x}"))
                .collect::<String>()
        });
        NetApiBufferFree(Some(buf as *const c_void));
        sid
    }?;
    let buf = read(2)?;
    let sign_ins = unsafe {
        let info = &*(buf as *const USER_INFO_2);
        let sign_ins = SignIns {
            last: info.usri2_last_logon,
            count: info.usri2_num_logons,
        };
        NetApiBufferFree(Some(buf as *const c_void));
        sign_ins
    };
    Some((sid, sign_ins))
}

/// Whether the end user's account exists and its password can't be chosen anymore: a restart came between the password step
/// and fleetd finishing setup, so they sign in at Windows' own tile. False if the account can't be read.
fn has_password(state: &State, record: Option<&CreatedAccount>, account: Option<(&str, SignIns)>) -> bool {
    state.ready() && account.is_some() && !may_set_password(record, &state.username, account)
}

/// The record that lets the end user try again after a refused sign-in, or None if nothing changes. Windows checks the right
/// to sign in here after the password, so it counts this refusal as a sign-in although the account is still unused. Any other
/// change is another sign-in.
fn after_refusal(record: CreatedAccount, username: &str, result: NTSTATUS, account: Option<(&str, SignIns)>) -> Option<CreatedAccount> {
    let (sid, sign_ins) = account?;
    let ours = record.username == username && record.sid == sid && record.submitted;
    let only_this_refusal =
        sign_ins == record.refused || result == STATUS_LOGON_TYPE_NOT_GRANTED && sign_ins.count == record.refused.count.wrapping_add(1);
    (ours && result.is_err() && only_this_refusal).then_some(CreatedAccount {
        submitted: false,
        refused: sign_ins,
        ..record
    })
}

fn record_refused_sign_in(username: &str, result: NTSTATUS) {
    let account = existing_account(username);
    let account = account.as_ref().map(|(sid, sign_ins)| (sid.as_str(), *sign_ins));
    let Some(record) = created_account().and_then(|a| after_refusal(a, username, result, account)) else {
        log("the password can't be chosen again after this refusal");
        return;
    };
    save_created_account(&record);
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
    /// Whether LogonUI took the last field updates. A refused one is sent again on the next ticks, up to MAX_RESENDS.
    static DELIVERED: Cell<bool> = const { Cell::new(true) };
    static RESENDS: Cell<u32> = const { Cell::new(0) };
}

const MAX_RESENDS: u32 = 5;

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
        let changed = SHOWN.with(|s| *s.borrow() != now);
        let resend = !DELIVERED.get();
        if !changed && !resend {
            return;
        }
        let was_ready = SHOWN.with(|s| s.borrow().ready());
        let ready = now.ready();
        let text = wide(&now.status_text());
        if changed {
            log(&format!("state: phase {}", now.phase));
        }
        // Updated first: LogonUI reads the fields back through GetFieldState while it handles the events.
        SHOWN.with(|s| *s.borrow_mut() = now);
        let Some((events, cred)) = live_events() else {
            // A credential advised later reads the fields through GetFieldState.
            DELIVERED.set(true);
            RESENDS.set(0);
            return;
        };
        let mut ok = true;
        unsafe {
            ok &= events.SetFieldString(&cred, FID_STATUS, PCWSTR(text.as_ptr())).is_ok();
            if ready != was_ready || resend {
                for id in [FID_PASSWORD, FID_CONFIRM, FID_SUBMIT] {
                    ok &= events.SetFieldState(&cred, id, field_visibility(ready)).is_ok();
                }
            }
            // Only when the boxes appear: a resend mustn't pull the cursor out of the box the end user is typing in.
            if ready && !was_ready {
                let _ = events.SetFieldInteractiveState(&cred, FID_PASSWORD, CPFIS_FOCUSED);
            }
        }
        let tries = match (ok, changed) {
            (true, _) => 0,
            (false, true) => 1,
            (false, false) => RESENDS.get() + 1,
        };
        if tries == 1 {
            log("LogonUI refused a field update: sending it again");
        }
        if tries > MAX_RESENDS {
            // GetFieldState still gives LogonUI the right state whenever it asks.
            log("LogonUI kept refusing field updates: stopped resending");
            DELIVERED.set(true);
            RESENDS.set(0);
        } else {
            DELIVERED.set(ok);
            RESENDS.set(tries);
        }
    });
}

/// Overwrites a buffer with volatile writes, which the compiler can't remove as dead stores before the memory is freed.
fn zero<T: Copy + Default>(buf: &mut [T]) {
    for x in buf.iter_mut() {
        unsafe { std::ptr::write_volatile(x, T::default()) };
    }
    std::sync::atomic::compiler_fence(Ordering::SeqCst);
}

/// Overwrites a password before it's dropped or replaced, so it doesn't linger in freed memory.
fn wipe(s: &mut String) {
    zero(unsafe { s.as_bytes_mut() });
    s.clear();
}

#[implement(ICredentialProviderCredential)]
struct Credential {
    password: RefCell<String>,
    confirm: RefCell<String>,
    /// The account of the last credential handed to LogonUI, until it reports the result.
    submitted: RefCell<String>,
}

// LogonUI can release a credential with text still in the boxes.
impl Drop for Credential {
    fn drop(&mut self) {
        self.clear_passwords();
    }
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
    let record = match rc {
        0 => existing_account(username).map(|(sid, _)| CreatedAccount {
            username: username.to_string(),
            sid,
            submitted: true,
            ..Default::default()
        }),
        NERR_USER_EXISTS => {
            let account = existing_account(username);
            let account = account.as_ref().map(|(sid, sign_ins)| (sid.as_str(), *sign_ins));
            let Some(record) = created_account().filter(|a| may_set_password(Some(a), username, account)) else {
                log(&format!("refusing to use existing account {username}"));
                return Err(
                    "An account with this name already exists on this computer. Try restarting. If that doesn't help, contact your IT team.".into(),
                );
            };
            let pw = USER_INFO_1003 {
                usri1003_password: PWSTR(pass.0.as_ptr() as *mut u16),
            };
            let rc = unsafe { NetUserSetInfo(PCWSTR::null(), PCWSTR(name.as_ptr()), 1003, &pw as *const _ as *const u8, None) };
            if rc != 0 {
                return Err(password_error(rc));
            }
            Some(CreatedAccount { submitted: true, ..record })
        }
        rc => return Err(password_error(rc)),
    };
    add_to_users_group(username);
    if !fullname.is_empty() {
        let full = wide(fullname);
        let fi = USER_INFO_1011 {
            usri1011_full_name: PWSTR(full.as_ptr() as *mut u16),
        };
        unsafe { NetUserSetInfo(PCWSTR::null(), PCWSTR(name.as_ptr()), 1011, &fi as *const _ as *const u8, None) };
    }
    // Saved before Windows gets the password, so that a power loss can't come in between. Unsaved, the password isn't submitted.
    if !record.is_some_and(|a| save_created_account(&a)) {
        // Without the record a retry would refuse this account as someone else's, so an unrecorded account goes.
        if rc == 0 {
            match unsafe { NetUserDel(PCWSTR::null(), PCWSTR(name.as_ptr())) } {
                0 => log(&format!("couldn't record account {username}, removed it")),
                rc => log(&format!("couldn't record account {username}, and couldn't remove it (error {rc})")),
            }
        }
        return Err("Couldn't set up your account. Try again, or contact your IT team.".into());
    }
    if rc == 0 {
        log(&format!("account created: {username}"));
    } else {
        log(&format!("account password set again: {username}"));
    }
    Ok(())
}

/// NetUserAdd doesn't add the account to Users, so signing in would depend on Users holding Authenticated Users and
/// INTERACTIVE, which some hardened images remove. A failure only gets logged: that default may still let the account in.
fn add_to_users_group(username: &str) {
    let mut sid = [0u8; SECURITY_MAX_SID_SIZE as usize];
    let mut sid_len = sid.len() as u32;
    let psid = PSID(sid.as_mut_ptr() as *mut c_void);
    let mut group = [0u16; 257];
    let mut group_len = group.len() as u32;
    let mut domain = [0u16; 257];
    let mut domain_len = domain.len() as u32;
    let mut kind = SID_NAME_USE::default();
    // The group's name is localized, so it's looked up by SID.
    let named = unsafe {
        CreateWellKnownSid(WinBuiltinUsersSid, None, Some(psid), &mut sid_len).and_then(|()| {
            LookupAccountSidW(
                PCWSTR::null(),
                psid,
                Some(PWSTR(group.as_mut_ptr())),
                &mut group_len,
                Some(PWSTR(domain.as_mut_ptr())),
                &mut domain_len,
                &mut kind,
            )
        })
    };
    if let Err(e) = named {
        log(&format!("couldn't find the Users group: {e}"));
        return;
    }
    let mut member = computer_name();
    member.extend(format!("\\{username}\0").encode_utf16());
    let info = LOCALGROUP_MEMBERS_INFO_3 {
        lgrmi3_domainandname: PWSTR(member.as_mut_ptr()),
    };
    match unsafe { NetLocalGroupAddMembers(PCWSTR::null(), PCWSTR(group.as_ptr()), 3, &info as *const _ as *const u8, 1) } {
        0 | ERROR_MEMBER_IN_ALIAS => {}
        rc => log(&format!("couldn't add account {username} to the Users group (error {rc})")),
    }
}

/// A UTF-16 password buffer that's overwritten when dropped.
struct Zeroed(Vec<u16>);

impl Drop for Zeroed {
    fn drop(&mut self) {
        zero(&mut self.0);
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
        let result = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| -> Result<String, String> {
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
            let pkg = negotiate_package()?;
            create_account(&state.username, &state.name, &password)?;
            let domain = computer_name();
            let user: Vec<u16> = state.username.encode_utf16().collect();
            let mut pass: Vec<u16> = password.encode_utf16().collect();
            let (buf, len) = unsafe { kerb_pack(&domain, &user, &pass) };
            zero(&mut pass);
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
            Ok(state.username)
        }));
        match result {
            Ok(Ok(username)) => {
                self.clear_passwords();
                if let Ok(mut submitted) = self.submitted.try_borrow_mut() {
                    *submitted = username;
                }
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
        let username = self
            .submitted
            .try_borrow_mut()
            .map(|mut s| std::mem::take(&mut *s))
            .unwrap_or_default();
        if ntsstatus.0 != 0 {
            record_refused_sign_in(&username, ntsstatus);
            // GetSerialization already cleared what it submitted, so boxes left filled would submit nothing.
            self.clear_password_fields();
        }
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
        let decided = Decision {
            hid_others: FILTER_HID_OTHERS.load(Ordering::SeqCst),
            left_to_windows: FILTER_LEFT_TO_WINDOWS.load(Ordering::SeqCst),
        };
        let offered = offers_tile(cpus, state.done(), decided);
        log(&format!("tile: scenario {} phase {} offered {offered}", cpus.0, state.phase));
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
        let credential = slot.get_or_insert_with(|| {
            Credential {
                password: RefCell::new(String::new()),
                confirm: RefCell::new(String::new()),
                submitted: RefCell::new(String::new()),
            }
            .into()
        });
        Ok(credential.clone())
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

/// Turns off every provider but Fleet's and returns how many it turned off. Does nothing unless Fleet's own tile is listed
/// and still allowed: its registration may be incomplete, or another filter or a policy may have turned it off, and hiding
/// the others then would leave the sign-in screen without a tile.
fn hide_others(providers: &[GUID], allow: &mut [BOOL]) -> usize {
    let fleet_allowed = providers
        .iter()
        .zip(allow.iter())
        .any(|(clsid, a)| *clsid == CLSID_FLEET_SIGN_IN && a.as_bool());
    if !fleet_allowed {
        return 0;
    }
    let mut hidden = 0;
    for (clsid, a) in providers.iter().zip(allow.iter_mut()) {
        if *clsid != CLSID_FLEET_SIGN_IN && a.as_bool() {
            *a = BOOL(0);
            hidden += 1;
        }
    }
    hidden
}

/// Whether Windows' own password tile is listed and allowed, for an end user who already has a password.
fn windows_password_allowed(providers: &[GUID], allow: &[BOOL]) -> bool {
    providers
        .iter()
        .zip(allow)
        .any(|(clsid, a)| *clsid == CLSID_WINDOWS_PASSWORD && a.as_bool())
}

/// What the filter decides for the sign-in screen. Neither is set once the sign-in screen is normal Windows again.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct Decision {
    hid_others: bool,
    left_to_windows: bool,
}

/// Hides the other providers while the gate is up, unless the end user has a password and Windows' own tile can take it. None
/// for other scenarios: LogonUI asks for them too, right after the sign-in screen's, and what's decided for that one stays.
fn decide(
    cpus: CREDENTIAL_PROVIDER_USAGE_SCENARIO,
    gate: bool,
    has_password: bool,
    providers: &[GUID],
    allow: &mut [BOOL],
) -> Option<Decision> {
    if cpus != CPUS_LOGON {
        return None;
    }
    let left_to_windows = gate && has_password && windows_password_allowed(providers, allow);
    Some(Decision {
        hid_others: gate && !left_to_windows && hide_others(providers, allow) > 0,
        left_to_windows,
    })
}

/// Whether Fleet's tile is offered. Always when the filter just hid the other tiles, even if setup ended in between: the screen
/// keeps one.
fn offers_tile(cpus: CREDENTIAL_PROVIDER_USAGE_SCENARIO, done: bool, decided: Decision) -> bool {
    cpus == CPUS_LOGON && (decided.hid_others || !(done || decided.left_to_windows))
}

/// The record once the sign-in is left to Windows, or None if nothing changes. A sign-in at Windows' own tile doesn't reach this
/// provider, so the password counts as submitted from then on.
fn after_decision(record: CreatedAccount, username: &str, decided: Decision) -> Option<CreatedAccount> {
    (decided.left_to_windows && record.username == username && !record.submitted).then_some(CreatedAccount { submitted: true, ..record })
}

/// The last decision, for SetUsageScenario, which LogonUI calls after Filter in the same process.
static FILTER_HID_OTHERS: AtomicBool = AtomicBool::new(false);
static FILTER_LEFT_TO_WINDOWS: AtomicBool = AtomicBool::new(false);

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
        let (providers, allow): (&[GUID], &mut [BOOL]) = if rgclsidproviders.is_null() || rgballow.is_null() {
            (&[], &mut [])
        } else {
            unsafe {
                (
                    std::slice::from_raw_parts(rgclsidproviders, cproviders as usize),
                    std::slice::from_raw_parts_mut(rgballow, cproviders as usize),
                )
            }
        };
        // Only between the end of Windows setup and the end of zero-touch setup. Safe Mode stays a way in for IT.
        let safe_mode = unsafe { GetSystemMetrics(SM_CLEANBOOT) } != 0;
        let state = State::read();
        let gate = !safe_mode && !setup_in_progress() && !state.done();
        let account = state.ready().then(|| existing_account(&state.username)).flatten();
        let account = account.as_ref().map(|(sid, sign_ins)| (sid.as_str(), *sign_ins));
        let record = created_account();
        let has_password = has_password(&state, record.as_ref(), account);
        let Some(decided) = decide(cpus, gate, has_password, providers, allow) else {
            return Ok(());
        };
        log(&format!(
            "filter: {cproviders} providers, phase {}, gate {gate}, account {}, record {}, has password {has_password}: {decided:?}",
            state.phase,
            account.is_some(),
            record.is_some()
        ));
        if let Some(record) = record.and_then(|a| after_decision(a, &state.username, decided)) {
            save_created_account(&record);
        }
        FILTER_HID_OTHERS.store(decided.hid_others, Ordering::SeqCst);
        FILTER_LEFT_TO_WINDOWS.store(decided.left_to_windows, Ordering::SeqCst);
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
    use windows::Win32::Security::Credentials::{STATUS_ACCOUNT_DISABLED, STATUS_LOGON_FAILURE};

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
    fn state_file() {
        let dir = std::env::temp_dir().join(format!("fleet-sign-in-state-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join(STATE_FILE);
        let _ = std::fs::remove_file(&path);
        assert!(State::read_from(&path).done(), "missing file opens the sign-in screen");
        std::fs::write(&path, b"{\"phase\":\"ready\",\"username\":\"jane.doe\"}").unwrap();
        assert!(State::read_from(&path).ready());
        std::fs::write(&path, b"{\"phase\":").unwrap();
        let unreadable = State::read_from(&path);
        assert!(!unreadable.done() && !unreadable.ready(), "unreadable file keeps the gate up");
        std::fs::remove_dir_all(&dir).unwrap();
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
        assert_eq!(
            State {
                phase: "done".into(),
                status: "Restart this computer to sign in.".into(),
                ..Default::default()
            }
            .status_text(),
            "Restart this computer to sign in."
        );
        assert_eq!(
            State {
                phase: "ready".into(),
                username: "Administrator".into(),
                ..Default::default()
            }
            .status_text(),
            "Setup couldn't finish. Contact your IT team."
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
    fn hides_others_only_while_fleet_is_allowed() {
        let other = GUID::from_u128(0x60b78e88_ead8_445c_9cfd_0b87f74ea6cd);
        let providers = [other, CLSID_FLEET_SIGN_IN, other];

        let mut allow = [BOOL(1), BOOL(1), BOOL(0)];
        assert_eq!(hide_others(&providers, &mut allow), 1);
        assert_eq!(allow, [BOOL(0), BOOL(1), BOOL(0)]);

        let mut allow = [BOOL(1), BOOL(0), BOOL(1)];
        assert_eq!(hide_others(&providers, &mut allow), 0, "Fleet's tile is already off");
        assert_eq!(allow, [BOOL(1), BOOL(0), BOOL(1)]);

        let mut allow = [BOOL(1), BOOL(1)];
        assert_eq!(hide_others(&[other, other], &mut allow), 0, "Fleet's tile isn't listed");
        assert_eq!(hide_others(&[], &mut []), 0);
    }

    #[test]
    fn password_only_for_an_unused_created_account() {
        let created = CreatedAccount {
            username: "jane.doe".into(),
            sid: "0105".into(),
            ..Default::default()
        };
        let unused = Some(("0105", SignIns::default()));
        assert!(may_set_password(Some(&created), "jane.doe", unused));
        assert!(!may_set_password(Some(&created), "john.doe", unused));
        assert!(!may_set_password(None, "jane.doe", unused));
        assert!(
            !may_set_password(Some(&created), "jane.doe", Some(("0106", SignIns::default()))),
            "another account with the name"
        );
        let at = |last, count| Some(("0105", SignIns { last, count }));
        for sign_ins in [at(1000, 1), at(1000, 0), at(0, 1)] {
            assert!(
                !may_set_password(Some(&created), "jane.doe", sign_ins),
                "signed in to, though not recorded"
            );
        }
        assert!(!may_set_password(Some(&created), "jane.doe", None), "the account can't be read");
        let submitted = CreatedAccount {
            submitted: true,
            ..created
        };
        assert!(!may_set_password(Some(&submitted), "jane.doe", unused), "Windows has the password");

        let mut refused = CreatedAccount {
            submitted: false,
            refused: SignIns { last: 1000, count: 1 },
            ..submitted
        };
        assert!(
            may_set_password(Some(&refused), "jane.doe", at(1000, 1)),
            "Windows refused the only sign-in"
        );
        for sign_ins in [at(2000, 2), at(2000, 1), at(1000, 2), at(0, 0)] {
            assert!(!may_set_password(Some(&refused), "jane.doe", sign_ins), "not the refused sign-in");
        }
        assert!(
            !may_set_password(Some(&refused), "jane.doe", Some(("0106", refused.refused))),
            "another account with the name"
        );
        refused.submitted = true;
        assert!(!may_set_password(Some(&refused), "jane.doe", at(1000, 1)), "submitted again");

        let no_sid: CreatedAccount = serde_json::from_str(r#"{"username":"jane.doe","submitted":false}"#).unwrap();
        assert!(!may_set_password(Some(&no_sid), "jane.doe", unused), "a record without a SID");
        assert!(serde_json::from_str::<CreatedAccount>(r#"{"username":"jane.doe","sid":"0105"}"#).is_err());
    }

    #[test]
    fn left_to_windows_once_the_end_user_has_a_password() {
        let ready = State {
            phase: "ready".into(),
            username: "jane.doe".into(),
            ..Default::default()
        };
        let mut record = CreatedAccount {
            username: "jane.doe".into(),
            sid: "0105".into(),
            submitted: true,
            ..Default::default()
        };
        let account = Some(("0105", SignIns::default()));
        assert!(has_password(&ready, Some(&record), account));
        assert!(has_password(&ready, None, account), "no record");
        assert!(!has_password(&ready, Some(&record), None), "no account, or it can't be read");
        let setup = State {
            phase: "setup".into(),
            ..ready.clone()
        };
        assert!(!has_password(&setup, Some(&record), account), "only at the password step");
        record.submitted = false;
        assert!(!has_password(&ready, Some(&record), account), "the password can still be chosen");
    }

    #[test]
    fn sign_in_screen_offers_fleet_or_windows() {
        let providers = [CLSID_WINDOWS_PASSWORD, CLSID_FLEET_SIGN_IN];
        let (on, off) = (BOOL(1), BOOL(0));
        // The gate, whether the end user has a password, and what's allowed. Then what's allowed after it, and whether Fleet's
        // tile is offered, also if setup is done by then.
        for (gate, password, allowed, after, offered, offered_when_done) in [
            (true, false, [on, on], [off, on], true, true),
            (true, true, [on, on], [on, on], false, false),
            (true, true, [off, on], [off, on], true, false),
            (false, false, [on, on], [on, on], true, false),
            (false, true, [on, on], [on, on], true, false),
        ] {
            let mut allow = allowed;
            let decided = decide(CPUS_LOGON, gate, password, &providers, &mut allow).unwrap();
            let case = format!("gate {gate}, password {password}, allowed {allowed:?}: {decided:?}");
            assert_eq!(allow, after, "{case}");
            assert_eq!(offers_tile(CPUS_LOGON, false, decided), offered, "{case}");
            assert_eq!(offers_tile(CPUS_LOGON, true, decided), offered_when_done, "{case}");
            assert!(!offers_tile(CPUS_UNLOCK_WORKSTATION, false, decided), "{case}");
        }

        let mut allow = [on, on];
        assert_eq!(
            decide(CPUS_PLAP, true, false, &providers, &mut allow),
            None,
            "the sign-in screen's decision stays"
        );
        assert_eq!(allow, [on, on]);

        let refused = || CreatedAccount {
            username: "jane.doe".into(),
            sid: "0105".into(),
            refused: SignIns { last: 1000, count: 1 },
            ..Default::default()
        };
        let windows = Decision {
            hid_others: false,
            left_to_windows: true,
        };
        let fleet = Decision {
            hid_others: true,
            left_to_windows: false,
        };
        assert!(after_decision(refused(), "jane.doe", windows).unwrap().submitted);
        assert!(
            after_decision(refused(), "jane.doe", fleet).is_none(),
            "the end user can still choose again"
        );
        assert!(after_decision(refused(), "john.doe", windows).is_none());
        let submitted = CreatedAccount {
            submitted: true,
            ..refused()
        };
        assert!(after_decision(submitted, "jane.doe", windows).is_none(), "saved already");
    }

    #[test]
    fn replaces_a_file_another_process_has_open() {
        use std::os::windows::fs::OpenOptionsExt;
        let dir = std::env::temp_dir().join(format!("fleet-sign-in-replace-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join(ACCOUNT_FILE);
        replace_file(&path, b"first").unwrap();
        replace_file(&path, b"2nd").unwrap();
        assert_eq!(std::fs::read(&path).unwrap(), b"2nd");

        const FILE_SHARE_READ: u32 = 1;
        let open = || {
            std::fs::OpenOptions::new()
                .read(true)
                .share_mode(FILE_SHARE_READ)
                .open(&path)
                .unwrap()
        };
        let reader = open();
        assert!(replace_file(&path, b"third").is_err());
        assert_eq!(std::fs::read(&path).unwrap(), b"2nd", "a failed save leaves the old content");
        assert_eq!(std::fs::read_dir(&dir).unwrap().count(), 1, "and no other file");
        drop(reader);

        let reader = open();
        let closes = std::thread::spawn(move || {
            std::thread::sleep(std::time::Duration::from_millis(75));
            drop(reader);
        });
        replace_file(&path, b"third").unwrap();
        closes.join().unwrap();
        assert_eq!(std::fs::read(&path).unwrap(), b"third");
        std::fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn records_only_a_refused_sign_in_of_the_created_account() {
        let submitted = || CreatedAccount {
            username: "jane.doe".into(),
            sid: "0105".into(),
            submitted: true,
            refused: SignIns { last: 1000, count: 1 },
        };
        let before = SignIns { last: 1000, count: 1 };
        let now = SignIns { last: 2000, count: 2 };
        let refused = STATUS_LOGON_TYPE_NOT_GRANTED;

        let again = after_refusal(submitted(), "jane.doe", refused, Some(("0105", now))).unwrap();
        assert_eq!(again.refused, now, "the last refusal counts");
        assert!(may_set_password(Some(&again), "jane.doe", Some(("0105", now))));
        assert!(
            after_refusal(submitted(), "jane.doe", refused, Some(("0105", before))).is_some(),
            "a Windows that doesn't count this refusal"
        );
        for count in [1, 3] {
            assert!(
                after_refusal(submitted(), "jane.doe", refused, Some(("0105", SignIns { last: 2000, count }))).is_none(),
                "not this refusal alone, count {count}"
            );
        }

        for result in [STATUS_LOGON_FAILURE, STATUS_ACCOUNT_DISABLED] {
            let again = after_refusal(submitted(), "jane.doe", result, Some(("0105", before))).unwrap();
            assert!(may_set_password(Some(&again), "jane.doe", Some(("0105", before))), "{result:?}");
            for sign_ins in [now, SignIns { last: 2000, count: 1 }] {
                assert!(
                    after_refusal(submitted(), "jane.doe", result, Some(("0105", sign_ins))).is_none(),
                    "{result:?} doesn't count as a sign-in"
                );
            }
        }
        for sign_ins in [before, now] {
            assert!(after_refusal(submitted(), "jane.doe", NTSTATUS(0), Some(("0105", sign_ins))).is_none());
        }
        assert!(after_refusal(submitted(), "john.doe", refused, Some(("0105", now))).is_none());
        assert!(
            after_refusal(submitted(), "jane.doe", refused, Some(("0106", now))).is_none(),
            "another account with the name"
        );
        assert!(
            after_refusal(submitted(), "jane.doe", refused, None).is_none(),
            "the account can't be read"
        );
        let not_submitted = CreatedAccount {
            submitted: false,
            ..submitted()
        };
        assert!(after_refusal(not_submitted, "jane.doe", refused, Some(("0105", now))).is_none());
    }

    #[test]
    fn password_errors() {
        assert!(password_error(NERR_PASSWORD_TOO_SHORT).contains("password rules"));
        assert!(password_error(5).contains("error 5"));
    }
}
