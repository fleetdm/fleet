//! Fleet zero-touch logon-screen plugin (POC). A Windows credential provider with one tile, logon scenario only.
//!
//! The stand-in agent writes C:\ProgramData\FleetZT\state.json. Until its phase is "ready", the tile shows status text and
//! hides the password fields, so nobody can sign in before setup finishes. When ready, the user chooses a password; the
//! plugin creates the local account from the identity in state.json and hands Windows the credentials to sign in.
//!
//! The same class is also a credential provider filter (registered under Credential Provider Filters): while the gate is up,
//! LogonUI offers no other provider, so the sign-in screen shows no "Other user" tile and no other way past the gate.
//!
//! Everything runs on LogonUI's UI thread (apartment model), so state lives in thread-locals and RefCells.
#![allow(non_snake_case)]

use serde::Deserialize;
use std::cell::RefCell;
use std::ffi::c_void;
use std::io::Write;
use windows::Win32::Foundation::*;
use windows::Win32::Graphics::Gdi::HBITMAP;
use windows::Win32::NetworkManagement::NetManagement::*;
use windows::Win32::Security::Authentication::Identity::*;
use windows::Win32::System::Com::*;
use windows::Win32::System::Registry::{RegGetValueW, HKEY_LOCAL_MACHINE, RRF_RT_REG_DWORD};
use windows::Win32::System::WindowsProgramming::GetComputerNameW;
use windows::Win32::UI::Shell::*;
use windows::Win32::UI::WindowsAndMessaging::{KillTimer, SetTimer};
use windows_core::{implement, IUnknown, IUnknownImpl, Interface, Ref, BOOL, GUID, HRESULT, PCWSTR, PSTR, PWSTR};

pub const CLSID_FLEET_ZT: GUID = GUID::from_u128(0x035f1b93_32a5_477e_86a6_3657a6f8244e);

const STATE_PATH: &str = r"C:\ProgramData\FleetZT\state.json";
const ACCOUNT_PATH: &str = r"C:\ProgramData\FleetZT\account.json";
const LOG_PATH: &str = r"C:\ProgramData\FleetZT\cp.log";

const FID_TITLE: u32 = 0;
const FID_STATUS: u32 = 1;
const FID_PASSWORD: u32 = 2;
const FID_CONFIRM: u32 = 3;
const FID_SUBMIT: u32 = 4;
const FIELD_COUNT: u32 = 5;

const TITLE: &str = "Set up this computer";

fn log(msg: &str) {
    if let Ok(mut f) = std::fs::OpenOptions::new().create(true).append(true).open(LOG_PATH) {
        let _ = writeln!(f, "{:?} {}", std::time::SystemTime::now(), msg);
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
    fn read() -> State {
        std::fs::read(STATE_PATH).ok().and_then(|b| serde_json::from_slice(&b).ok()).unwrap_or_default()
    }
    fn ready(&self) -> bool {
        self.phase == "ready" && !self.username.is_empty()
    }
    fn status_text(&self) -> String {
        if self.ready() {
            format!("Welcome, {}. Choose a password for this computer.", if self.name.is_empty() { &self.username } else { &self.name })
        } else if self.status.is_empty() {
            "Getting this computer ready. This can take a few minutes.".to_string()
        } else {
            self.status.clone()
        }
    }
}

// The credential that LogonUI currently has advised, so the UI-thread timer can push field updates to it.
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

// Runs on LogonUI's UI thread via its message loop (thread timer, no window).
unsafe extern "system" fn on_timer(_: HWND, _: u32, _: usize, _: u32) {
    let _ = std::panic::catch_unwind(|| {
        let now = State::read();
        let changed = SHOWN.with(|s| *s.borrow() != now);
        if !changed {
            return;
        }
        let was_ready = SHOWN.with(|s| s.borrow().ready());
        LIVE.with(|l| {
            if let Some(live) = l.borrow().as_ref() {
                unsafe {
                    let text = wide(&now.status_text());
                    let _ = live.events.SetFieldString(&live.cred, FID_STATUS, PCWSTR(text.as_ptr()));
                    if now.ready() != was_ready {
                        for id in [FID_PASSWORD, FID_CONFIRM, FID_SUBMIT] {
                            let _ = live.events.SetFieldState(&live.cred, id, field_visibility(now.ready()));
                        }
                        if now.ready() {
                            let _ = live.events.SetFieldInteractiveState(&live.cred, FID_PASSWORD, CPFIS_FOCUSED);
                        }
                    }
                }
            }
        });
        log(&format!("state -> phase={} status={:?}", now.phase, now.status));
        SHOWN.with(|s| *s.borrow_mut() = now);
    });
}

#[implement(ICredentialProviderCredential)]
struct Credential {
    password: RefCell<String>,
    confirm: RefCell<String>,
}

impl Credential {
    fn clear_passwords(&self) {
        self.password.borrow_mut().clear();
        self.confirm.borrow_mut().clear();
    }
}

fn create_or_update_account(username: &str, fullname: &str, password: &str) -> Result<(), String> {
    let name = wide(username);
    let pass = wide(password);
    let info = USER_INFO_1 {
        usri1_name: PWSTR(name.as_ptr() as *mut u16),
        usri1_password: PWSTR(pass.as_ptr() as *mut u16),
        usri1_password_age: 0,
        usri1_priv: USER_PRIV_USER,
        usri1_home_dir: PWSTR::null(),
        usri1_comment: PWSTR::null(),
        usri1_flags: UF_SCRIPT | UF_DONT_EXPIRE_PASSWD,
        usri1_script_path: PWSTR::null(),
    };
    let rc = unsafe { NetUserAdd(PCWSTR::null(), 1, &info as *const _ as *const u8, None) };
    if rc == NERR_UserExists {
        let pw = USER_INFO_1003 { usri1003_password: PWSTR(pass.as_ptr() as *mut u16) };
        let rc = unsafe { NetUserSetInfo(PCWSTR::null(), PCWSTR(name.as_ptr()), 1003, &pw as *const _ as *const u8, None) };
        if rc != 0 {
            return Err(format!("NetUserSetInfo(1003) failed: {rc}"));
        }
    } else if rc != 0 {
        return Err(format!("NetUserAdd failed: {rc}"));
    }
    if !fullname.is_empty() {
        let full = wide(fullname);
        let fi = USER_INFO_1011 { usri1011_full_name: PWSTR(full.as_ptr() as *mut u16) };
        unsafe { NetUserSetInfo(PCWSTR::null(), PCWSTR(name.as_ptr()), 1011, &fi as *const _ as *const u8, None) };
    }
    let _ = std::fs::write(ACCOUNT_PATH, format!("{{\"username\":{:?}}}", username));
    Ok(())
}

fn computer_name() -> Vec<u16> {
    let mut buf = [0u16; 64];
    let mut n = buf.len() as u32;
    unsafe {
        let _ = GetComputerNameW(Some(PWSTR(buf.as_mut_ptr())), &mut n);
    }
    buf[..n as usize].to_vec()
}

// KERB_INTERACTIVE_UNLOCK_LOGON packed into one CoTaskMem buffer: the struct, then the strings, with each Buffer field
// holding the string's offset from the start of the buffer (what LogonUI and LSA expect from a credential provider).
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
        let us = LSA_UNICODE_STRING { Length: bytes as u16, MaximumLength: bytes as u16, Buffer: PWSTR(off as *mut u16) };
        off += bytes;
        us
    };
    let logon = KERB_INTERACTIVE_UNLOCK_LOGON {
        Logon: KERB_INTERACTIVE_LOGON { MessageType: KerbInteractiveLogon, LogonDomainName: put(domain), UserName: put(user), Password: put(pass) },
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
        let ls = LSA_STRING { Length: 9, MaximumLength: 10, Buffer: PSTR(name.as_mut_ptr()) };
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
        let timer = unsafe { SetTimer(None, 0, 1000, Some(on_timer)) };
        LIVE.with(|l| *l.borrow_mut() = Some(Live { events, cred, timer }));
        log(&format!("credential advised, timer={timer}"));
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
        log("credential unadvised");
        Ok(())
    }

    fn SetSelected(&self) -> windows_core::Result<BOOL> {
        Ok(BOOL(0))
    }

    fn SetDeselected(&self) -> windows_core::Result<()> {
        self.clear_passwords();
        Ok(())
    }

    fn GetFieldState(&self, id: u32, pcpfs: *mut CREDENTIAL_PROVIDER_FIELD_STATE, pcpfis: *mut CREDENTIAL_PROVIDER_FIELD_INTERACTIVE_STATE) -> windows_core::Result<()> {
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
            FID_PASSWORD => co_str(&self.password.borrow()),
            FID_CONFIRM => co_str(&self.confirm.borrow()),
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
        if id == FID_SUBMIT { Ok(FID_CONFIRM) } else { Err(E_INVALIDARG.into()) }
    }

    fn GetComboBoxValueCount(&self, _: u32, _: *mut u32, _: *mut u32) -> windows_core::Result<()> {
        Err(E_NOTIMPL.into())
    }

    fn GetComboBoxValueAt(&self, _: u32, _: u32) -> windows_core::Result<PWSTR> {
        Err(E_NOTIMPL.into())
    }

    fn SetStringValue(&self, id: u32, psz: &PCWSTR) -> windows_core::Result<()> {
        let v = if psz.is_null() { String::new() } else { unsafe { psz.to_string() }.unwrap_or_default() };
        match id {
            FID_PASSWORD => *self.password.borrow_mut() = v,
            FID_CONFIRM => *self.confirm.borrow_mut() = v,
            _ => return Err(E_INVALIDARG.into()),
        }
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
            log(&format!("GetSerialization: {msg}"));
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
            let state = State::read();
            if !state.ready() {
                return Err("Setup isn't finished yet.".into());
            }
            let (password, confirm) = (self.password.borrow().clone(), self.confirm.borrow().clone());
            if password.is_empty() {
                return Err("Choose a password.".into());
            }
            if password != confirm {
                return Err("The passwords don't match.".into());
            }
            create_or_update_account(&state.username, &state.name, &password)?;
            log(&format!("account ready: {}", state.username));
            let pkg = negotiate_package()?;
            let domain = computer_name();
            let user: Vec<u16> = state.username.encode_utf16().collect();
            let pass: Vec<u16> = password.encode_utf16().collect();
            let (buf, len) = unsafe { kerb_pack(&domain, &user, &pass) };
            if buf.is_null() {
                return Err("out of memory".into());
            }
            unsafe {
                (*pcpcs).ulAuthenticationPackage = pkg;
                (*pcpcs).clsidCredentialProvider = CLSID_FLEET_ZT;
                (*pcpcs).cbSerialization = len;
                (*pcpcs).rgbSerialization = buf;
                *pcpgsr = CPGSR_RETURN_CREDENTIAL_FINISHED;
            }
            Ok(())
        }));
        self.clear_passwords();
        match result {
            Ok(Ok(())) => {
                log("GetSerialization: returning credentials");
                Ok(())
            }
            Ok(Err(msg)) => fail(&msg),
            Err(_) => fail("Something went wrong. Try again."),
        }
    }

    fn ReportResult(&self, ntsstatus: NTSTATUS, ntssubstatus: NTSTATUS, _: *mut PWSTR, _: *mut CREDENTIAL_PROVIDER_STATUS_ICON) -> windows_core::Result<()> {
        log(&format!("ReportResult status={:#x} substatus={:#x}", ntsstatus.0, ntssubstatus.0));
        Ok(())
    }
}

#[implement(ICredentialProvider)]
struct Provider {
    credential: RefCell<Option<ICredentialProviderCredential>>,
}

impl ICredentialProvider_Impl for Provider_Impl {
    fn SetUsageScenario(&self, cpus: CREDENTIAL_PROVIDER_USAGE_SCENARIO, _: u32) -> windows_core::Result<()> {
        log(&format!("SetUsageScenario {}", cpus.0));
        // LogonUI reads field text before it advises the credential, so the first state must be loaded here.
        SHOWN.with(|s| *s.borrow_mut() = State::read());
        if cpus == CPUS_LOGON { Ok(()) } else { Err(E_NOTIMPL.into()) }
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
            let p = CoTaskMemAlloc(std::mem::size_of::<CREDENTIAL_PROVIDER_FIELD_DESCRIPTOR>()) as *mut CREDENTIAL_PROVIDER_FIELD_DESCRIPTOR;
            if p.is_null() {
                return Err(E_OUTOFMEMORY.into());
            }
            p.write(CREDENTIAL_PROVIDER_FIELD_DESCRIPTOR { dwFieldID: index, cpft, pszLabel: co_str(label)?, guidFieldType: GUID::zeroed() });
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
            *slot = Some(Credential { password: RefCell::new(String::new()), confirm: RefCell::new(String::new()) }.into());
        }
        Ok(slot.as_ref().unwrap().clone())
    }
}

/// Windows setup (OOBE included) is still running: OOBE's own sign-ins must keep every provider.
fn setup_in_progress() -> bool {
    ["SystemSetupInProgress", "OOBEInProgress"].iter().any(|name| {
        let (key, value) = (wide(r"SYSTEM\Setup"), wide(name));
        let mut data: u32 = 0;
        let mut size = std::mem::size_of::<u32>() as u32;
        let rc = unsafe {
            RegGetValueW(HKEY_LOCAL_MACHINE, PCWSTR(key.as_ptr()), PCWSTR(value.as_ptr()), RRF_RT_REG_DWORD, None,
                Some(&mut data as *mut u32 as *mut c_void), Some(&mut size))
        };
        rc == ERROR_SUCCESS && data != 0
    })
}

#[implement(ICredentialProviderFilter)]
struct Filter;

impl ICredentialProviderFilter_Impl for Filter_Impl {
    fn Filter(&self, cpus: CREDENTIAL_PROVIDER_USAGE_SCENARIO, _: u32, rgclsidproviders: *const GUID, rgballow: *mut BOOL, cproviders: u32) -> windows_core::Result<()> {
        // Only the sign-in screen, and only between the end of OOBE and the end user's first sign-in (the agent then
        // unregisters the class, filter included). "done" is a fallback in case that cleanup failed.
        let gate = cpus == CPUS_LOGON && !setup_in_progress() && State::read().phase != "done";
        let mut hidden = 0;
        if gate {
            for i in 0..cproviders as usize {
                unsafe {
                    if *rgclsidproviders.add(i) != CLSID_FLEET_ZT && (*rgballow.add(i)).as_bool() {
                        *rgballow.add(i) = BOOL(0);
                        hidden += 1;
                    }
                }
            }
        }
        log(&format!("Filter scenario {} providers {} gate {} hidden {}", cpus.0, cproviders, gate, hidden));
        Ok(())
    }

    fn UpdateRemoteCredential(&self, _: *const CREDENTIAL_PROVIDER_CREDENTIAL_SERIALIZATION, _: *mut CREDENTIAL_PROVIDER_CREDENTIAL_SERIALIZATION) -> windows_core::Result<()> {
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
        let provider: ICredentialProvider = Provider { credential: RefCell::new(None) }.into();
        unsafe { provider.query(riid, ppv).ok() }
    }

    fn LockServer(&self, _: BOOL) -> windows_core::Result<()> {
        Ok(())
    }
}

#[unsafe(no_mangle)]
pub extern "system" fn DllGetClassObject(rclsid: *const GUID, riid: *const GUID, ppv: *mut *mut c_void) -> HRESULT {
    unsafe {
        if ppv.is_null() || rclsid.is_null() {
            return E_INVALIDARG;
        }
        *ppv = std::ptr::null_mut();
        if *rclsid != CLSID_FLEET_ZT {
            return CLASS_E_CLASSNOTAVAILABLE;
        }
        let factory: IClassFactory = Factory.into();
        factory.query(riid, ppv)
    }
}

#[unsafe(no_mangle)]
pub extern "system" fn DllCanUnloadNow() -> HRESULT {
    S_FALSE
}
