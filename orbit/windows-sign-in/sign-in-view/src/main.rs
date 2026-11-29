//! Fleet's web view on the Windows sign-in screen, for Windows zero-touch setup.
//!
//! fleetd's broker runs it as a hidden low-privilege account on the sign-in desktop. It shows one full-screen page from
//! the configuration file fleetd writes (Fleet's sign-in page, then the setup page) and nothing else: navigation is
//! limited to Fleet's and the IdP's origins, and there are no new windows, downloads, file pickers, dialogs, context
//! menus, developer tools or browser shortcuts.
//!
//!   fleet-sign-in-view --config <view.json>   show the configured page until the configuration says to close
//!   fleet-sign-in-view --prewarm <url>        start WebView2 once and load url, then exit (during Windows setup)
#![windows_subsystem = "windows"]

use std::cell::RefCell;
use std::path::{Path, PathBuf};
use std::sync::mpsc;
use std::time::{Duration, Instant};

use serde::Deserialize;
use webview2_com::Microsoft::Web::WebView2::Win32::*;
use webview2_com::*;
use windows::Win32::Foundation::{E_POINTER, HWND, LPARAM, LRESULT, RECT, WPARAM};
use windows::Win32::System::Com::{COINIT_APARTMENTTHREADED, CoInitializeEx};
use windows::Win32::System::LibraryLoader::GetModuleHandleW;
use windows::Win32::UI::Input::KeyboardAndMouse::{GetKeyState, SetFocus, VK_CONTROL, VK_MENU};
use windows::Win32::UI::WindowsAndMessaging::*;
use windows_core::{HSTRING, Interface, PCWSTR, w};

const POLL_MS: u32 = 500;
const PREWARM_TIMEOUT: Duration = Duration::from_secs(150);
const EXIT_BROWSER_FAILED: i32 = 3;
const EXIT_PREWARM_TIMEOUT: i32 = 4;
const EXIT_NO_TIMER: i32 = 5;
const EXIT_PREWARM_PAGE_FAILED: i32 = 6;
/// How long a page that failed to load (no network yet, Fleet or the IdP unreachable) stays on the error page before the
/// view loads it again. The end user has no reload key.
const RETRY_DELAY: Duration = Duration::from_secs(10);

/// Runs before any page script in every frame: no print dialog and no file pickers, either of which opens a file dialog,
/// a way out of the sign-in screen.
const GUARD_SCRIPT: &str = r#"(() => {
  const nothing = () => undefined;
  try { window.print = nothing; } catch (e) {}
  for (const f of ['showOpenFilePicker', 'showSaveFilePicker', 'showDirectoryPicker']) {
    try { Object.defineProperty(window, f, { value: undefined }); } catch (e) {}
  }
  try { HTMLInputElement.prototype.showPicker = nothing; } catch (e) {}
  document.addEventListener('click', (e) => {
    const t = e.target;
    if (t && t.closest && t.closest('input[type=file]')) { e.preventDefault(); e.stopImmediatePropagation(); }
  }, true);
})();"#;

/// fleetd's view configuration (orbit/pkg/zerotouch ViewConfig).
#[derive(Deserialize, Default, Clone, PartialEq, Debug)]
#[serde(default)]
struct ViewConfig {
    url: String,
    allowed_origins: Vec<String>,
    close: bool,
}

enum Mode {
    Config(PathBuf),
    Prewarm(String),
}

struct View {
    mode: Mode,
    webview: ICoreWebView2,
    controller: ICoreWebView2Controller,
    allowed: Vec<String>,
    current: String,
    started: Instant,
    failed_at: Option<Instant>,
}

thread_local! {
    static VIEW: RefCell<Option<View>> = const { RefCell::new(None) };
}

fn log(msg: &str) {
    // stderr goes to a file the broker opens, readable only by SYSTEM and Administrators.
    eprintln!("{msg}");
}

/// Whether the view may navigate to uri: a page on one of the allowed origins.
fn is_allowed(allowed: &[String], uri: &str) -> bool {
    if uri == "about:blank" {
        return true;
    }
    allowed.iter().any(|origin| {
        let origin = origin.trim_end_matches('/');
        !origin.is_empty() && (uri == origin || uri.starts_with(&format!("{origin}/")) || uri.starts_with(&format!("{origin}?")))
    })
}

/// Keys a sign-in form needs. Everything else that reaches the accelerator event (Ctrl and Alt combinations, function
/// keys) is dropped.
fn key_allowed(vk: u32, ctrl_or_alt: bool) -> bool {
    const ALLOWED: &[u32] = &[
        0x08, // Backspace
        0x09, // Tab
        0x0D, // Enter
        0x10, // Shift
        0x14, // Caps Lock
        0x1B, // Esc
        0x20, // Space
        0x23, // End
        0x24, // Home
        0x25, 0x26, 0x27, 0x28, // arrows
        0x2E, // Delete
        0xA0, 0xA1, // left and right Shift
    ];
    !ctrl_or_alt && ALLOWED.contains(&vk)
}

fn read_config(path: &Path) -> Option<ViewConfig> {
    std::fs::read(path).ok().and_then(|b| serde_json::from_slice(&b).ok())
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    let mode = match args.get(1).map(String::as_str) {
        Some("--config") if args.len() == 3 => Mode::Config(PathBuf::from(&args[2])),
        Some("--prewarm") if args.len() == 3 => Mode::Prewarm(args[2].clone()),
        Some("--help") | Some("-h") => {
            println!("usage: fleet-sign-in-view --config <view.json> | --prewarm <url>");
            return;
        }
        _ => {
            log("usage: fleet-sign-in-view --config <view.json> | --prewarm <url>");
            std::process::exit(2);
        }
    };
    let code = match run(mode) {
        Ok(code) => code,
        Err(e) => {
            log(&format!("view failed: {e}"));
            1
        }
    };
    std::process::exit(code);
}

fn run(mode: Mode) -> webview2_com::Result<i32> {
    unsafe { CoInitializeEx(None, COINIT_APARTMENTTHREADED).ok()? };
    let hwnd = create_window()?;

    let data_dir = std::env::var("LOCALAPPDATA")
        .map(PathBuf::from)
        .unwrap_or_else(|_| std::env::temp_dir());
    let data_dir = HSTRING::from(data_dir.join("FleetSignIn").join("WebView2").as_os_str());
    let environment = {
        let (tx, rx) = mpsc::channel();
        let options: ICoreWebView2EnvironmentOptions = CoreWebView2EnvironmentOptions::default().into();
        CreateCoreWebView2EnvironmentCompletedHandler::wait_for_async_operation(
            Box::new(move |handler| unsafe {
                CreateCoreWebView2EnvironmentWithOptions(PCWSTR::null(), &data_dir, &options, &handler)
                    .map_err(webview2_com::Error::WindowsError)
            }),
            Box::new(move |error, environment| {
                error?;
                tx.send(environment.ok_or_else(|| windows_core::Error::from(E_POINTER)))
                    .expect("send environment");
                Ok(())
            }),
        )?;
        rx.recv().map_err(|_| webview2_com::Error::SendError)??
    };
    let controller = {
        let (tx, rx) = mpsc::channel();
        CreateCoreWebView2ControllerCompletedHandler::wait_for_async_operation(
            Box::new(move |handler| unsafe {
                environment
                    .CreateCoreWebView2Controller(hwnd, &handler)
                    .map_err(webview2_com::Error::WindowsError)
            }),
            Box::new(move |error, controller| {
                error?;
                tx.send(controller.ok_or_else(|| windows_core::Error::from(E_POINTER)))
                    .expect("send controller");
                Ok(())
            }),
        )?;
        rx.recv().map_err(|_| webview2_com::Error::SendError)??
    };

    unsafe {
        let mut rect = RECT::default();
        GetClientRect(hwnd, &mut rect)?;
        controller.SetBounds(rect)?;
        controller.SetIsVisible(true)?;
    }
    let webview = unsafe { controller.CoreWebView2()? };
    lock_down(&webview, &controller)?;

    let allowed = match &mode {
        Mode::Prewarm(url) => vec![origin_of(url)],
        Mode::Config(_) => Vec::new(),
    };
    VIEW.with(|v| {
        *v.borrow_mut() = Some(View {
            mode,
            webview: webview.clone(),
            controller: controller.clone(),
            allowed,
            current: String::new(),
            started: Instant::now(),
            failed_at: None,
        })
    });
    if let Some(url) = VIEW.with(|v| match &v.borrow().as_ref().unwrap().mode {
        Mode::Prewarm(url) => Some(url.clone()),
        Mode::Config(_) => None,
    }) {
        unsafe { webview.Navigate(&HSTRING::from(url))? };
    } else {
        poll();
    }
    unsafe {
        // Without the timer the view never follows fleetd's configuration, not even to close. Exiting lets the broker
        // start it again.
        if SetTimer(Some(hwnd), 1, POLL_MS, None) == 0 {
            log("couldn't start the poll timer");
            return Ok(EXIT_NO_TIMER);
        }
        let _ = controller.MoveFocus(COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC);
    }

    let mut msg = MSG::default();
    loop {
        let r = unsafe { GetMessageW(&mut msg, None, 0, 0) };
        if r.0 == 0 || r.0 == -1 {
            break;
        }
        unsafe {
            let _ = TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }
    }
    Ok(msg.wParam.0 as i32)
}

fn origin_of(url: &str) -> String {
    match url.find("://") {
        Some(i) => match url[i + 3..].find('/') {
            Some(j) => url[..i + 3 + j].to_string(),
            None => url.to_string(),
        },
        None => url.to_string(),
    }
}

fn lock_down(webview: &ICoreWebView2, controller: &ICoreWebView2Controller) -> webview2_com::Result<()> {
    unsafe {
        let settings = webview.Settings()?;
        settings.SetAreDevToolsEnabled(false)?;
        settings.SetAreDefaultContextMenusEnabled(false)?;
        settings.SetIsStatusBarEnabled(false)?;
        settings.SetIsZoomControlEnabled(false)?;
        settings.SetAreDefaultScriptDialogsEnabled(false)?;
        settings.SetAreHostObjectsAllowed(false)?;
        settings.SetIsWebMessageEnabled(false)?;
        if let Ok(s3) = settings.cast::<ICoreWebView2Settings3>() {
            s3.SetAreBrowserAcceleratorKeysEnabled(false)?;
        }
        if let Ok(s4) = settings.cast::<ICoreWebView2Settings4>() {
            s4.SetIsPasswordAutosaveEnabled(false)?;
            s4.SetIsGeneralAutofillEnabled(false)?;
        }
        if let Ok(s5) = settings.cast::<ICoreWebView2Settings5>() {
            s5.SetIsPinchZoomEnabled(false)?;
        }
        if let Ok(s6) = settings.cast::<ICoreWebView2Settings6>() {
            s6.SetIsSwipeNavigationEnabled(false)?;
        }

        let mut token = 0i64;
        // Top-level navigation stays on Fleet's and the IdP's origins. Frames aren't limited: IdPs embed MFA widgets
        // from other origins, and a frame can't take the view anywhere.
        webview.add_NavigationStarting(
            &NavigationStartingEventHandler::create(Box::new(|_, args| {
                if let Some(args) = args {
                    let mut uri = windows_core::PWSTR::null();
                    args.Uri(&mut uri)?;
                    let uri = take_pwstr(uri);
                    let allowed = VIEW.with(|v| v.borrow().as_ref().map(|v| is_allowed(&v.allowed, &uri)).unwrap_or(false));
                    if !allowed {
                        log(&format!("navigation blocked: {}", origin_of(&uri)));
                        args.SetCancel(true)?;
                    }
                }
                Ok(())
            })),
            &mut token,
        )?;
        webview.add_NewWindowRequested(
            &NewWindowRequestedEventHandler::create(Box::new(|_, args| {
                if let Some(args) = args {
                    args.SetHandled(true)?;
                }
                Ok(())
            })),
            &mut token,
        )?;
        webview.add_WindowCloseRequested(&WindowCloseRequestedEventHandler::create(Box::new(|_, _| Ok(()))), &mut token)?;
        webview.add_PermissionRequested(
            &PermissionRequestedEventHandler::create(Box::new(|_, args| {
                if let Some(args) = args {
                    args.SetState(COREWEBVIEW2_PERMISSION_STATE_DENY)?;
                }
                Ok(())
            })),
            &mut token,
        )?;
        if let Ok(webview4) = webview.cast::<ICoreWebView2_4>() {
            webview4.add_DownloadStarting(
                &DownloadStartingEventHandler::create(Box::new(|_, args| {
                    if let Some(args) = args {
                        args.SetCancel(true)?;
                    }
                    Ok(())
                })),
                &mut token,
            )?;
        } else {
            log("downloads can't be blocked: WebView2 runtime too old");
            return Err(webview2_com::Error::WindowsError(windows_core::Error::from(E_POINTER)));
        }
        webview.add_ProcessFailed(
            &ProcessFailedEventHandler::create(Box::new(|_, args| {
                if let Some(args) = args {
                    let mut kind = COREWEBVIEW2_PROCESS_FAILED_KIND::default();
                    args.ProcessFailedKind(&mut kind)?;
                    log(&format!("WebView2 process failed: {}", kind.0));
                    // Without its browser or its page's renderer the view shows nothing the end user can use, and they
                    // can't reload it. The broker starts the view again. A frame's renderer only takes that frame.
                    if kind == COREWEBVIEW2_PROCESS_FAILED_KIND_BROWSER_PROCESS_EXITED
                        || kind == COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_EXITED
                        || kind == COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_UNRESPONSIVE
                    {
                        PostQuitMessage(EXIT_BROWSER_FAILED);
                    }
                }
                Ok(())
            })),
            &mut token,
        )?;
        webview.add_NavigationCompleted(
            &NavigationCompletedEventHandler::create(Box::new(|_, args| {
                let Some(args) = args else { return Ok(()) };
                let mut success = windows_core::BOOL(0);
                args.IsSuccess(&mut success)?;
                let mut status = COREWEBVIEW2_WEB_ERROR_STATUS::default();
                args.WebErrorStatus(&mut status)?;
                let prewarm = VIEW.with(|v| matches!(v.borrow().as_ref().map(|v| &v.mode), Some(Mode::Prewarm(_))));
                if prewarm {
                    // WebView2 started either way, which is what the prewarm is for; the exit code tells the broker how
                    // the page did.
                    if success.as_bool() {
                        log("prewarm done");
                        PostQuitMessage(0);
                    } else {
                        log(&format!("prewarm page failed to load: {}", status.0));
                        PostQuitMessage(EXIT_PREWARM_PAGE_FAILED);
                    }
                    return Ok(());
                }
                // A canceled navigation is one the view blocked, or a page replacing its own navigation: the page
                // shown is still fine.
                let failed = !success.as_bool() && status != COREWEBVIEW2_WEB_ERROR_STATUS_OPERATION_CANCELED;
                if failed {
                    log(&format!("page failed to load: {}", status.0));
                }
                VIEW.with(|v| {
                    if let Some(view) = v.borrow_mut().as_mut() {
                        view.failed_at = failed.then(Instant::now);
                    }
                });
                Ok(())
            })),
            &mut token,
        )?;
        controller.add_AcceleratorKeyPressed(
            &AcceleratorKeyPressedEventHandler::create(Box::new(|_, args| {
                if let Some(args) = args {
                    let mut vk = 0u32;
                    args.VirtualKey(&mut vk)?;
                    let ctrl_or_alt = GetKeyState(VK_CONTROL.0 as i32) < 0 || GetKeyState(VK_MENU.0 as i32) < 0;
                    if !key_allowed(vk, ctrl_or_alt) {
                        args.SetHandled(true)?;
                    }
                }
                Ok(())
            })),
            &mut token,
        )?;
    }
    // The guard must be in place before the first page loads, so this waits for WebView2 to register it. A failure ends
    // the view without loading anything.
    let (tx, rx) = mpsc::channel();
    let guarded = webview.clone();
    AddScriptToExecuteOnDocumentCreatedCompletedHandler::wait_for_async_operation(
        Box::new(move |handler| unsafe {
            guarded
                .AddScriptToExecuteOnDocumentCreated(&HSTRING::from(GUARD_SCRIPT), &handler)
                .map_err(webview2_com::Error::WindowsError)
        }),
        Box::new(move |error, _| {
            error?;
            tx.send(()).expect("send guard registration");
            Ok(())
        }),
    )?;
    rx.recv().map_err(|_| webview2_com::Error::SendError)?;
    Ok(())
}

fn take_pwstr(p: windows_core::PWSTR) -> String {
    if p.is_null() {
        return String::new();
    }
    let s = unsafe { p.to_string() }.unwrap_or_default();
    unsafe { windows::Win32::System::Com::CoTaskMemFree(Some(p.0 as *const _)) };
    s
}

/// Follows fleetd's configuration: navigates when the page changes, and closes when asked.
fn poll() {
    VIEW.with(|v| {
        let mut v = v.borrow_mut();
        let Some(view) = v.as_mut() else { return };
        match &view.mode {
            Mode::Prewarm(_) => {
                if view.started.elapsed() > PREWARM_TIMEOUT {
                    log("prewarm timed out");
                    unsafe { PostQuitMessage(EXIT_PREWARM_TIMEOUT) };
                }
            }
            Mode::Config(path) => {
                let Some(config) = read_config(path) else { return };
                if config.close {
                    unsafe { PostQuitMessage(0) };
                    return;
                }
                view.allowed = config.allowed_origins.clone();
                if config.url.is_empty() || config.url == view.current {
                    // Reload, rather than navigate to the configured page again, so a failure partway through the IdP's
                    // sign-in doesn't send the end user back to its start.
                    if view.failed_at.is_some_and(|t| t.elapsed() >= RETRY_DELAY) {
                        view.failed_at = None;
                        log("loading the page again");
                        if let Err(e) = unsafe { view.webview.Reload() } {
                            log(&format!("reload: {e}"));
                        }
                    }
                    return;
                }
                if !is_allowed(&view.allowed, &config.url) {
                    log("configured page isn't on an allowed origin");
                    return;
                }
                view.current = config.url.clone();
                view.failed_at = None;
                if let Err(e) = unsafe { view.webview.Navigate(&HSTRING::from(config.url.as_str())) } {
                    log(&format!("navigate: {e}"));
                }
            }
        }
    });
}

extern "system" fn window_proc(hwnd: HWND, msg: u32, wparam: WPARAM, lparam: LPARAM) -> LRESULT {
    match msg {
        // Nothing the end user does closes the view; fleetd does, through its configuration.
        WM_CLOSE => LRESULT(0),
        WM_SYSCOMMAND if (wparam.0 & 0xFFF0) == SC_CLOSE as usize => LRESULT(0),
        WM_TIMER => {
            poll();
            LRESULT(0)
        }
        WM_SIZE => {
            VIEW.with(|v| {
                if let Some(view) = v.borrow().as_ref() {
                    let mut rect = RECT::default();
                    unsafe {
                        if GetClientRect(hwnd, &mut rect).is_ok() {
                            let _ = view.controller.SetBounds(rect);
                        }
                    }
                }
            });
            LRESULT(0)
        }
        WM_SETFOCUS => {
            VIEW.with(|v| {
                if let Some(view) = v.borrow().as_ref() {
                    unsafe {
                        let _ = view.controller.MoveFocus(COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC);
                    }
                }
            });
            LRESULT(0)
        }
        WM_DESTROY => {
            unsafe { PostQuitMessage(0) };
            LRESULT(0)
        }
        _ => unsafe { DefWindowProcW(hwnd, msg, wparam, lparam) },
    }
}

fn create_window() -> windows_core::Result<HWND> {
    unsafe {
        let instance = GetModuleHandleW(None)?;
        let class = w!("FleetSignInView");
        let wc = WNDCLASSEXW {
            cbSize: std::mem::size_of::<WNDCLASSEXW>() as u32,
            lpfnWndProc: Some(window_proc),
            hInstance: instance.into(),
            hCursor: LoadCursorW(None, IDC_ARROW)?,
            lpszClassName: class,
            ..Default::default()
        };
        if RegisterClassExW(&wc) == 0 {
            return Err(windows_core::Error::from_thread());
        }
        let (w, h) = (GetSystemMetrics(SM_CXSCREEN), GetSystemMetrics(SM_CYSCREEN));
        let hwnd = CreateWindowExW(
            WS_EX_TOPMOST,
            class,
            w!("Fleet"),
            WS_POPUP | WS_VISIBLE,
            0,
            0,
            w,
            h,
            None,
            None,
            Some(instance.into()),
            None,
        )?;
        let _ = SetForegroundWindow(hwnd);
        let _ = SetFocus(Some(hwnd));
        Ok(hwnd)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn allowed_navigation() {
        let allowed = vec!["https://fleet.example.com".to_string(), "https://idp.example.com/".to_string()];
        for ok in [
            "https://fleet.example.com",
            "https://fleet.example.com/mdm/sso?initiator=setup_experience",
            "https://idp.example.com/sso/saml",
            "https://fleet.example.com?x=1",
            "about:blank",
        ] {
            assert!(is_allowed(&allowed, ok), "{ok}");
        }
        for bad in [
            "https://fleet.example.com.evil.example/",
            "https://evil.example/https://fleet.example.com/",
            "http://fleet.example.com/",
            "file:///C:/Windows/System32/cmd.exe",
            "",
        ] {
            assert!(!is_allowed(&allowed, bad), "{bad}");
        }
        assert!(!is_allowed(&[], "https://fleet.example.com/"));
        assert!(!is_allowed(&["".to_string()], "https://fleet.example.com/"));
    }

    #[test]
    fn keys() {
        assert!(key_allowed(0x09, false));
        assert!(key_allowed(0x08, false));
        assert!(!key_allowed(0x09, true), "Ctrl+Tab");
        assert!(!key_allowed(0x70, false), "F1");
        assert!(!key_allowed(0x56, true), "Ctrl+V");
        assert!(!key_allowed(0x73, true), "Alt+F4");
    }

    #[test]
    fn origins() {
        assert_eq!(origin_of("https://fleet.example.com/login"), "https://fleet.example.com");
        assert_eq!(origin_of("https://fleet.example.com"), "https://fleet.example.com");
        assert_eq!(origin_of("https://fleet.example.com:8443/x/y"), "https://fleet.example.com:8443");
    }
}
