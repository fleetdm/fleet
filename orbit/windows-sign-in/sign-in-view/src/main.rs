//! Fleet's web view on the Windows sign-in screen, for Windows zero-touch setup.
//!
//! fleetd's broker runs it as a hidden low-privilege account on the sign-in desktop. It shows one page from the
//! configuration file fleetd writes (Fleet's sign-in page, then the setup page), centered over a background that covers
//! every display, and nothing else: navigation is limited to Fleet's and the IdP's origins, and there are no new windows,
//! downloads, file pickers, dialogs, context menus, PDF save or print buttons, developer tools or browser shortcuts.
//!
//!   fleet-sign-in-view --config <view.json>   show the configured page until the configuration says to close
//!   fleet-sign-in-view --prewarm <url>        start WebView2 once and load url, then exit (during Windows setup)
#![windows_subsystem = "windows"]

mod layout;
mod sign_in_page;

use sign_in_page::{canonical_url, next_page};

use std::cell::RefCell;
use std::path::{Path, PathBuf};
use std::sync::mpsc;
use std::time::{Duration, Instant};

use serde::Deserialize;
use webview2_com::Microsoft::Web::WebView2::Win32::*;
use webview2_com::*;
use windows::Win32::Foundation::{E_POINTER, HWND, LPARAM, LRESULT, POINT, RECT, WPARAM};
use windows::Win32::Graphics::Gdi::{
    BI_RGB, BITMAPINFO, BITMAPINFOHEADER, BeginPaint, DIB_RGB_COLORS, EndPaint, GetMonitorInfoW, HALFTONE, HDC, InvalidateRect,
    MONITOR_DEFAULTTOPRIMARY, MONITORINFO, MonitorFromPoint, PAINTSTRUCT, SRCCOPY, SetBrushOrgEx, SetStretchBltMode, StretchDIBits,
};
use windows::Win32::System::Com::{COINIT_APARTMENTTHREADED, CoInitializeEx};
use windows::Win32::System::LibraryLoader::GetModuleHandleW;
use windows::Win32::UI::HiDpi::{
    DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, GetDpiForMonitor, MDT_EFFECTIVE_DPI, SetProcessDpiAwarenessContext,
};
use windows::Win32::UI::Input::KeyboardAndMouse::{GetKeyState, SetFocus, VK_CONTROL, VK_LCONTROL, VK_LMENU, VK_MENU, VK_RMENU, VK_SHIFT};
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

/// The PDF viewer toolbar items the sign-in view hides. Save, Save As and Print are the ones that matter; the menus, search
/// and full screen serve no sign-in page. Zoom, rotate, fit page and the page selector stay: they only change how it shows.
const PDF_TOOLBAR_HIDDEN: COREWEBVIEW2_PDF_TOOLBAR_ITEMS = COREWEBVIEW2_PDF_TOOLBAR_ITEMS(
    COREWEBVIEW2_PDF_TOOLBAR_ITEMS_SAVE.0
        | COREWEBVIEW2_PDF_TOOLBAR_ITEMS_SAVE_AS.0
        | COREWEBVIEW2_PDF_TOOLBAR_ITEMS_PRINT.0
        | COREWEBVIEW2_PDF_TOOLBAR_ITEMS_MORE_SETTINGS.0
        | COREWEBVIEW2_PDF_TOOLBAR_ITEMS_BOOKMARKS.0
        | COREWEBVIEW2_PDF_TOOLBAR_ITEMS_FULL_SCREEN.0
        | COREWEBVIEW2_PDF_TOOLBAR_ITEMS_PAGE_LAYOUT.0
        | COREWEBVIEW2_PDF_TOOLBAR_ITEMS_SEARCH.0,
);

/// Runs before any page script in every frame: no print dialog, no file pickers and no Windows share sheet, each of which
/// opens a dialog or app that is a way out of the sign-in screen. It also runs in about:blank frames; the contentWindow
/// getters stay for runtimes that skip them. Shadow roots are made open, so the click listener sees a file input inside
/// one that a page asked to be closed. Printing is also silent (--kiosk-printing), so there's no print dialog even if a
/// page gets past this.
const GUARD_SCRIPT: &str = r#"(() => {
  const nothing = () => undefined;
  const guard = (w) => {
    try {
      if (w.__fleetGuarded) return;
      w.__fleetGuarded = true;
      w.print = nothing;
      for (const f of ['showOpenFilePicker', 'showSaveFilePicker', 'showDirectoryPicker']) {
        try { Object.defineProperty(w, f, { value: undefined }); } catch (e) {}
      }
      for (const f of ['share', 'canShare']) {
        try { Object.defineProperty(w.Navigator.prototype, f, { value: undefined }); } catch (e) {}
      }
      w.HTMLInputElement.prototype.showPicker = nothing;
      const attachShadow = w.Element.prototype.attachShadow;
      w.Element.prototype.attachShadow = function (init) {
        return attachShadow.call(this, init && typeof init === 'object' ? { ...init, mode: 'open' } : init);
      };
      const element = w.HTMLElement.prototype;
      const click = element.click;
      element.click = function () {
        if (String(this.tagName).toUpperCase() === 'INPUT' && String(this.type).toLowerCase() === 'file') return;
        return click.call(this);
      };
      w.addEventListener('click', (e) => {
        const path = e.composedPath ? e.composedPath() : [e.target];
        if (path.some((n) => n instanceof w.HTMLInputElement && String(n.type).toLowerCase() === 'file')) {
          e.preventDefault(); e.stopImmediatePropagation();
        }
      }, true);
      for (const [proto, prop] of [[w.HTMLIFrameElement.prototype, 'contentWindow'], [w.HTMLIFrameElement.prototype, 'contentDocument']]) {
        const d = Object.getOwnPropertyDescriptor(proto, prop);
        Object.defineProperty(proto, prop, { configurable: false, get() {
          const v = d.get.call(this);
          if (v) guard(prop === 'contentWindow' ? v : v.defaultView);
          return v;
        } });
      }
    } catch (e) {}
  };
  guard(window);
})();"#;

/// Shown until fleetd has Fleet's page for the view: fleetd hasn't reached Fleet yet.
const WAITING_PAGE: &str = r#"<!doctype html><html><head><meta charset="utf-8"><title>Fleet</title></head>
<body style="margin:0;height:100vh;display:flex;align-items:center;justify-content:center;font:16px 'Segoe UI',sans-serif;
background:#fff;color:#192147"><div style="max-width:32em;text-align:center"><p style="font-size:24px">Getting this computer
ready</p><p>Connecting to your organization. Make sure this computer is connected to the internet. If this takes more than
a few minutes, contact your IT team.</p></div></body></html>"#;

/// Shown in place of the waiting page while fleetd checks for its own update before the sign-in page: an update restarts
/// fleetd, which mustn't happen once the end user is signing in.
const UPDATING_PAGE: &str = r#"<!doctype html><html><head><meta charset="utf-8"><title>Fleet</title></head>
<body style="margin:0;height:100vh;display:flex;align-items:center;justify-content:center;font:16px 'Segoe UI',sans-serif;
background:#fff;color:#192147"><div style="max-width:32em;text-align:center"><p style="font-size:24px">Checking for
updates</p><p>Getting the latest setup software for this computer. This can take a few minutes. Keep this computer on and
connected to the internet.</p></div></body></html>"#;

/// fleetd's view configuration (orbit/pkg/zerotouch ViewConfig).
#[derive(Deserialize, Default, Clone, PartialEq, Debug)]
#[serde(default)]
struct ViewConfig {
    url: String,
    /// Fleet's current sign-in link. `url` keeps an older one that differs only in its sign-in error.
    latest_url: String,
    allowed_origins: Vec<String>,
    close: bool,
    /// Show the waiting page, also after another page: Fleet doesn't hold the host, so no sign-in page can work.
    waiting: bool,
    /// While no page is configured, show the updating page rather than the waiting page.
    updating: bool,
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
    /// Origins the view was sent to by a redirect or a page's own script from an allowed origin: a federated IdP, or the
    /// IdP's MFA provider. They stay allowed while the view runs.
    learned: Vec<String>,
    /// The page the view last loaded from the configuration.
    current: String,
    /// The page the view shows now, wherever the end user went from current.
    page: String,
    /// The top-level navigation under way, if any.
    navigation: Option<u64>,
    /// Whether the end user started that navigation, rather than the view or a page's script.
    navigation_by_user: bool,
    /// Set just before the view starts a load itself: WebView2 reports those as user initiated too.
    own_start: bool,
    /// The navigation under way when the view blocked its redirect: it ends canceled, and its page didn't load.
    blocked: Option<u64>,
    /// Whether the next retry loads the configured page again, rather than reloading the page shown.
    renavigate: bool,
    waiting: bool,
    /// Whether the local page shown is the updating page.
    updating: bool,
    started: Instant,
    failed_at: Option<Instant>,
}

thread_local! {
    static VIEW: RefCell<Option<View>> = const { RefCell::new(None) };
    static LAYOUT: RefCell<Option<Layout>> = const { RefCell::new(None) };
}

/// The page's place in the window and the background around it, for the current displays.
struct Layout {
    page: RECT,
    scale: f64,
    background_width: i32,
    background_height: i32,
    background: Vec<u32>,
}

fn log(msg: &str) {
    use std::io::Write;
    // stderr goes to a file the broker opens, readable only by SYSTEM and Administrators. A failed write (a full disk)
    // is ignored: eprintln! would panic, inside a WebView2 callback.
    let _ = writeln!(std::io::stderr(), "{msg}");
}

thread_local! {
    static LOGGED: RefCell<Vec<String>> = const { RefCell::new(Vec::new()) };
}

/// Logs msg the first time only, for lines a page or the poll can repeat without end; up to a limit of distinct lines.
fn log_once(msg: String) {
    let first = LOGGED
        .try_with(|l| {
            let Ok(mut l) = l.try_borrow_mut() else { return false };
            if l.len() >= 100 || l.contains(&msg) {
                return false;
            }
            l.push(msg.clone());
            true
        })
        .unwrap_or(false);
    if first {
        log(&msg);
    }
}

/// Whether a top-level navigation the view didn't start itself may go ahead: a page on an allowed or learned origin, or
/// an https page that Fleet, the IdP or a page they sent the end user to sent the view to (a redirect, or the page's
/// script rather than a click). Links the end user clicks only go to allowed or learned origins.
fn may_navigate(allowed: &[String], learned: &[String], uri: &str, user_initiated: bool, redirected: bool) -> bool {
    if is_allowed(allowed, uri) || is_allowed(learned, uri) {
        return true;
    }
    uri.starts_with("https://") && (redirected || !user_initiated)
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

/// Modifier keys held with a key that reaches the accelerator event.
#[derive(Clone, Copy, Default)]
struct Modifiers {
    ctrl: bool,
    shift: bool,
    left_alt: bool,
    /// Right Alt is AltGr on many layouts (Windows reports Left Ctrl with it): it types characters like @ on German ones.
    alt_gr: bool,
}

/// Keys a sign-in form needs. Everything else that reaches the accelerator event (browser shortcuts, function keys,
/// Alt combinations) is dropped.
fn key_allowed(vk: u32, m: Modifiers) -> bool {
    const ALLOWED: &[u32] = &[
        0x08, // Backspace
        0x09, // Tab
        0x0D, // Enter
        0x10, // Shift
        0x14, // Caps Lock
        0x15, 0x16, 0x17, 0x18, 0x19, 0x1A, // IME: Kana/Hangul, IME on, Junja, Final, Hanja/Kanji, IME off
        0x1B, // Esc
        0x1C, 0x1D, 0x1E, 0x1F, // IME: Convert, Nonconvert, Accept, Mode change
        0x20, // Space
        0x21, 0x22, // Page Up, Page Down
        0x23, // End
        0x24, // Home
        0x25, 0x26, 0x27, 0x28, // arrows
        0x2D, // Insert
        0x2E, // Delete
        0xA0, 0xA1, // left and right Shift
        0xE5, // IME processing a key
    ];
    let character = (0x30..=0x5A).contains(&vk) || (0xBA..=0xE2).contains(&vk);
    if m.alt_gr && !m.left_alt {
        return character || ALLOWED.contains(&vk);
    }
    if m.left_alt {
        return false;
    }
    if m.ctrl {
        // Editing: select all, copy, cut, paste, undo, redo. With Shift only redo: browser shortcuts use Ctrl+Shift.
        return matches!(vk, 0x41 | 0x43 | 0x56 | 0x58 | 0x59 | 0x5A) && (!m.shift || vk == 0x5A);
    }
    ALLOWED.contains(&vk)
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
    unsafe {
        // Sharp text at any display scaling; best effort.
        let _ = SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
        CoInitializeEx(None, COINIT_APARTMENTTHREADED).ok()?;
    }
    let hwnd = create_window()?;

    let data_dir = std::env::var("LOCALAPPDATA")
        .map(PathBuf::from)
        .unwrap_or_else(|_| std::env::temp_dir());
    let data_dir = HSTRING::from(data_dir.join("FleetSignIn").join("WebView2").as_os_str());
    let environment = {
        let (tx, rx) = mpsc::channel();
        let options = CoreWebView2EnvironmentOptions::default();
        unsafe { options.set_additional_browser_arguments("--kiosk-printing".to_string()) };
        let options: ICoreWebView2EnvironmentOptions = options.into();
        CreateCoreWebView2EnvironmentCompletedHandler::wait_for_async_operation(
            Box::new(move |handler| unsafe {
                CreateCoreWebView2EnvironmentWithOptions(PCWSTR::null(), &data_dir, &options, &handler)
                    .map_err(webview2_com::Error::WindowsError)
            }),
            Box::new(move |error, environment| {
                error?;
                // The receiver waits below; a send fails only if it's gone, and then nobody needs the result.
                let _ = tx.send(environment.ok_or_else(|| windows_core::Error::from(E_POINTER)));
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
                let _ = tx.send(controller.ok_or_else(|| windows_core::Error::from(E_POINTER)));
                Ok(())
            }),
        )?;
        rx.recv().map_err(|_| webview2_com::Error::SendError)??
    };

    place_page(&controller)?;
    unsafe { controller.SetIsVisible(true)? };
    let webview = unsafe { controller.CoreWebView2()? };
    lock_down(&webview, &controller)?;

    let (allowed, prewarm_url) = match &mode {
        Mode::Prewarm(url) => (vec![origin_of(url)], Some(url.clone())),
        Mode::Config(_) => (Vec::new(), None),
    };
    VIEW.with(|v| {
        *v.borrow_mut() = Some(View {
            mode,
            webview: webview.clone(),
            controller: controller.clone(),
            allowed,
            learned: Vec::new(),
            current: String::new(),
            page: String::new(),
            navigation: None,
            navigation_by_user: false,
            own_start: false,
            blocked: None,
            renavigate: false,
            waiting: false,
            updating: false,
            started: Instant::now(),
            failed_at: None,
        })
    });
    if let Some(url) = prewarm_url {
        VIEW.with(|v| {
            if let Some(view) = v.borrow_mut().as_mut() {
                view.own_start = true;
            }
        });
        unsafe { webview.Navigate(&HSTRING::from(url))? };
    } else {
        poll();
    }
    unsafe {
        // Without the timer the view never follows fleetd's configuration, not even to close. Exiting lets the broker
        // start it again.
        if SetTimer(Some(hwnd), 1, POLL_MS, None) == 0 {
            log("couldn't start the poll timer");
            close_view();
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
    close_view();
    Ok(msg.wParam.0 as i32)
}

/// Releases WebView2 while the thread is still whole: released during thread-local teardown, it sends the window
/// messages whose handler reads the view's (already destroyed) state.
fn close_view() {
    if let Ok(Some(view)) = VIEW.try_with(|v| v.try_borrow_mut().ok().and_then(|mut v| v.take())) {
        unsafe {
            let _ = view.controller.Close();
        }
    }
}

/// The scheme and host of a URL, for the log and the learned origins. The rest can carry tokens or credentials, so it's
/// dropped; a URL without "://" (data:, mailto:, other schemes) gives only its scheme.
fn origin_of(url: &str) -> String {
    let Some(i) = url.find("://") else {
        return url.split_once(':').map(|(scheme, _)| format!("{scheme}:")).unwrap_or_default();
    };
    let rest = &url[i + 3..];
    let authority = &rest[..rest.find(['/', '?', '#']).unwrap_or(rest.len())];
    let host = authority.rsplit_once('@').map_or(authority, |(_, host)| host);
    if host.is_empty() {
        return String::new();
    }
    format!("{}{host}", &url[..i + 3])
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
        // Any https page can be a PDF, and the PDF viewer's Save button opens a native Save As dialog that the guard script
        // can't reach: a file browser on the sign-in desktop. Its Print button would print without asking.
        if let Ok(s7) = settings.cast::<ICoreWebView2Settings7>() {
            s7.SetHiddenPdfToolbarItems(PDF_TOOLBAR_HIDDEN)?;
        } else {
            log("the PDF viewer's save and print buttons can't be hidden: WebView2 runtime too old");
            return Err(webview2_com::Error::WindowsError(windows_core::Error::from(E_POINTER)));
        }

        let mut token = 0i64;
        // Top-level navigation stays on Fleet's and the IdP's origins, and the ones they send the view to (see
        // may_navigate). Frames aren't limited: IdPs embed MFA widgets from other origins, and a frame can't take the view
        // anywhere.
        webview.add_NavigationStarting(
            &NavigationStartingEventHandler::create(Box::new(|_, args| {
                if let Some(args) = args {
                    // A navigation that can't be read is blocked.
                    let mut uri = windows_core::PWSTR::null();
                    let read = args.Uri(&mut uri);
                    let uri = take_pwstr(uri);
                    let (mut user_initiated, mut redirected) = (windows_core::BOOL(1), windows_core::BOOL(0));
                    let mut navigation = 0u64;
                    let read = read
                        .and_then(|()| args.IsUserInitiated(&mut user_initiated))
                        .and_then(|()| args.NavigationId(&mut navigation));
                    if let Ok(args2) = args.cast::<ICoreWebView2NavigationStartingEventArgs2>() {
                        let _ = args2.IsRedirected(&mut redirected);
                    }
                    let allowed = read.is_ok()
                        && VIEW
                            .try_with(|v| {
                                let Ok(mut v) = v.try_borrow_mut() else { return false };
                                let Some(view) = v.as_mut() else { return false };
                                if view.waiting && uri.starts_with("data:") {
                                    view.navigation = Some(navigation);
                                    return true;
                                }
                                // Taken at every new start, so a load of the view's own that's blocked can't mark the next one.
                                let own_start = !redirected.as_bool() && std::mem::take(&mut view.own_start);
                                let ok = may_navigate(&view.allowed, &view.learned, &uri, user_initiated.as_bool(), redirected.as_bool());
                                let origin = origin_of(&uri);
                                if ok && !is_allowed(&view.allowed, &uri) && !view.learned.contains(&origin) {
                                    log(&format!("navigation to a new origin allowed: {origin}"));
                                    view.learned.push(origin);
                                }
                                if ok {
                                    // A redirect keeps its navigation's ID and who started it.
                                    if !redirected.as_bool() {
                                        view.navigation_by_user = user_initiated.as_bool() && !own_start;
                                    }
                                    view.navigation = Some(navigation);
                                } else if redirected.as_bool() && view.navigation == Some(navigation) && !view.navigation_by_user {
                                    // The view's own load, or a page's script, went somewhere it won't follow. A blocked link
                                    // the end user clicked leaves the page shown as it was.
                                    view.blocked = Some(navigation);
                                }
                                ok
                            })
                            .unwrap_or(false);
                    if !allowed {
                        log_once(format!("navigation blocked: {}", origin_of(&uri)));
                        args.SetCancel(true)?;
                    }
                }
                Ok(())
            })),
            &mut token,
        )?;
        // A certificate error is never clicked through: on a hostile network the page could be a fake IdP sign-in.
        if let Ok(webview14) = webview.cast::<ICoreWebView2_14>() {
            webview14.add_ServerCertificateErrorDetected(
                &ServerCertificateErrorDetectedEventHandler::create(Box::new(|_, args| {
                    if let Some(args) = args {
                        log("certificate error, page refused");
                        args.SetAction(COREWEBVIEW2_SERVER_CERTIFICATE_ERROR_ACTION_CANCEL)?;
                    }
                    Ok(())
                })),
                &mut token,
            )?;
        }
        // No native credential dialog for HTTP authentication.
        if let Ok(webview10) = webview.cast::<ICoreWebView2_10>() {
            webview10.add_BasicAuthenticationRequested(
                &BasicAuthenticationRequestedEventHandler::create(Box::new(|_, args| {
                    if let Some(args) = args {
                        args.SetCancel(true)?;
                    }
                    Ok(())
                })),
                &mut token,
            )?;
        }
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
        // A link to a scheme another app handles (ms-settings:, mailto:) would start that app on the sign-in desktop.
        if let Ok(webview18) = webview.cast::<ICoreWebView2_18>() {
            webview18.add_LaunchingExternalUriScheme(
                &LaunchingExternalUriSchemeEventHandler::create(Box::new(|_, args| {
                    if let Some(args) = args {
                        log_once("external app launch blocked".to_string());
                        args.SetCancel(true)?;
                    }
                    Ok(())
                })),
                &mut token,
            )?;
        } else {
            log("external app launches can't be blocked: WebView2 runtime too old");
            return Err(webview2_com::Error::WindowsError(windows_core::Error::from(E_POINTER)));
        }
        // No native certificate picker: the request goes on without a client certificate.
        if let Ok(webview5) = webview.cast::<ICoreWebView2_5>() {
            webview5.add_ClientCertificateRequested(
                &ClientCertificateRequestedEventHandler::create(Box::new(|_, args| {
                    if let Some(args) = args {
                        args.SetHandled(true)?;
                    }
                    Ok(())
                })),
                &mut token,
            )?;
        } else {
            log("certificate pickers can't be blocked: WebView2 runtime too old");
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
        // The page shown, also after a page changes its own address.
        webview.add_SourceChanged(
            &SourceChangedEventHandler::create(Box::new(|sender, _| {
                let Some(sender) = sender else { return Ok(()) };
                let mut uri = windows_core::PWSTR::null();
                let read = sender.Source(&mut uri);
                let uri = take_pwstr(uri);
                let _ = VIEW.try_with(|v| {
                    if let Ok(mut v) = v.try_borrow_mut()
                        && let Some(view) = v.as_mut()
                    {
                        view.page = if read.is_ok() { uri } else { String::new() };
                    }
                });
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
                let prewarm = VIEW
                    .try_with(|v| {
                        v.try_borrow()
                            .is_ok_and(|v| matches!(v.as_ref().map(|v| &v.mode), Some(Mode::Prewarm(_))))
                    })
                    .unwrap_or(false);
                let canceled = status == COREWEBVIEW2_WEB_ERROR_STATUS_OPERATION_CANCELED;
                let mut navigation = 0u64;
                let read = args.NavigationId(&mut navigation).is_ok();
                let blocked = canceled
                    && read
                    && VIEW
                        .try_with(|v| {
                            v.try_borrow()
                                .is_ok_and(|v| v.as_ref().is_some_and(|v| v.blocked == Some(navigation)))
                        })
                        .unwrap_or(false);
                if prewarm {
                    // WebView2 started either way, which is what the prewarm is for; the exit code tells the broker how
                    // the page did. A page replacing its own navigation cancels the first one: wait for the second.
                    if !success.as_bool() && canceled && !blocked {
                        return Ok(());
                    }
                    if success.as_bool() {
                        log("prewarm done");
                        PostQuitMessage(0);
                    } else {
                        log(&format!("prewarm page failed to load: {}", status.0));
                        PostQuitMessage(EXIT_PREWARM_PAGE_FAILED);
                    }
                    return Ok(());
                }
                // A canceled navigation is a link the view blocked, or a page replacing its own navigation: the page
                // shown is still fine. One whose redirect the view blocked didn't load.
                let failed = !success.as_bool() && (!canceled || blocked);
                if failed {
                    log(&format!("page failed to load: {}", status.0));
                }
                let _ = VIEW.try_with(|v| {
                    if let Ok(mut v) = v.try_borrow_mut()
                        && let Some(view) = v.as_mut()
                    {
                        // An earlier navigation finishing late says nothing about the page now loading.
                        if !read || view.navigation.is_none() || view.navigation == Some(navigation) {
                            view.failed_at = failed.then(Instant::now);
                            // Reloading would load the page before the blocked one again.
                            view.renavigate = blocked;
                            view.navigation = None;
                        }
                        if blocked {
                            view.blocked = None;
                        }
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
                    let down = |k: u16| GetKeyState(k as i32) < 0;
                    // On layouts without AltGr, Right Alt is plain Alt: Windows adds Left Ctrl only for AltGr.
                    let alt_gr = down(VK_RMENU.0) && down(VK_LCONTROL.0);
                    let m = Modifiers {
                        ctrl: down(VK_CONTROL.0),
                        shift: down(VK_SHIFT.0),
                        left_alt: down(VK_LMENU.0) || (down(VK_MENU.0) && !alt_gr),
                        alt_gr,
                    };
                    if !key_allowed(vk, m) {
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
            let _ = tx.send(());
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

enum Action {
    None,
    Reload,
    Navigate(String),
    ShowWaiting,
    ShowUpdating,
}

/// Follows fleetd's configuration: navigates when the page changes, and closes when asked. WebView2 is called after the
/// view's state is released: it raises its events (which read that state) from inside those calls.
fn poll() {
    let Ok((webview, action)) = VIEW.try_with(|v| {
        let Ok(mut v) = v.try_borrow_mut() else {
            return (None, Action::None);
        };
        let Some(view) = v.as_mut() else { return (None, Action::None) };
        let action = match &view.mode {
            Mode::Prewarm(_) => {
                if view.started.elapsed() > PREWARM_TIMEOUT {
                    log("prewarm timed out");
                    unsafe { PostQuitMessage(EXIT_PREWARM_TIMEOUT) };
                }
                Action::None
            }
            Mode::Config(path) => match read_config(path) {
                None if view.current.is_empty() && !view.waiting => {
                    log("no view configuration yet");
                    view.waiting = true;
                    Action::ShowWaiting
                }
                None => Action::None,
                Some(config) if config.close => {
                    unsafe { PostQuitMessage(0) };
                    Action::None
                }
                Some(config) => {
                    view.allowed = config.allowed_origins.iter().map(|o| canonical_url(o)).collect();
                    let (url, latest_url) = (canonical_url(&config.url), canonical_url(&config.latest_url));
                    let next = next_page(&url, &latest_url, &view.current, &view.page, view.navigation.is_some());
                    if config.waiting || (config.url.is_empty() && view.current.is_empty()) {
                        let updating = config.updating && !config.waiting;
                        if !view.waiting || view.updating != updating {
                            view.waiting = true;
                            view.updating = updating;
                            view.current.clear();
                            view.failed_at = None;
                            if updating { Action::ShowUpdating } else { Action::ShowWaiting }
                        } else {
                            Action::None
                        }
                    } else if let Some(url) = next {
                        if !is_allowed(&view.allowed, url) {
                            log_once(format!("configured page isn't on an allowed origin: {}", origin_of(url)));
                            Action::None
                        } else {
                            view.current = url.to_string();
                            view.waiting = false;
                            view.failed_at = None;
                            view.own_start = true;
                            Action::Navigate(url.to_string())
                        }
                    } else if view.failed_at.is_some_and(|t| t.elapsed() >= RETRY_DELAY) {
                        view.failed_at = None;
                        view.own_start = true;
                        if std::mem::take(&mut view.renavigate) && !view.current.is_empty() {
                            log("loading the configured page again");
                            Action::Navigate(view.current.clone())
                        } else {
                            // Reload, rather than navigate to the configured page again, so a failure partway through
                            // the IdP's sign-in doesn't send the end user back to its start.
                            log("loading the page again");
                            Action::Reload
                        }
                    } else {
                        Action::None
                    }
                }
            },
        };
        (Some(view.webview.clone()), action)
    }) else {
        return;
    };
    let Some(webview) = webview else { return };
    let reload = matches!(action, Action::Reload);
    let result = unsafe {
        match action {
            Action::None => Ok(()),
            Action::Reload => webview.Reload(),
            Action::Navigate(url) => webview.Navigate(&HSTRING::from(url.as_str())),
            Action::ShowWaiting => webview.NavigateToString(&HSTRING::from(WAITING_PAGE)),
            Action::ShowUpdating => webview.NavigateToString(&HSTRING::from(UPDATING_PAGE)),
        }
    };
    if let Err(e) = result {
        log_once(format!("navigate: {e}"));
        // WebView2 refused to start it, so the next poll tries again: a reload after the retry delay, a page at once.
        let _ = VIEW.try_with(|v| {
            if let Ok(mut v) = v.try_borrow_mut()
                && let Some(view) = v.as_mut()
            {
                view.own_start = false;
                if reload {
                    view.failed_at = Some(Instant::now());
                } else {
                    view.current.clear();
                    view.waiting = false;
                }
            }
        });
    }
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
        // A display driver installed during setup, or a monitor plugged in: the view keeps covering every display.
        WM_DISPLAYCHANGE | WM_DPICHANGED => {
            lay_out(hwnd);
            LRESULT(0)
        }
        WM_SIZE => {
            if let Some(controller) = controller() {
                let _ = place_page(&controller);
            }
            LRESULT(0)
        }
        // WebView2 places its popups (select lists, IME) in screen coordinates; a display left of or above the main one moves
        // the window.
        WM_MOVE => {
            if let Some(controller) = controller() {
                let _ = unsafe { controller.NotifyParentWindowPositionChanged() };
            }
            LRESULT(0)
        }
        WM_ERASEBKGND => LRESULT(1),
        WM_PAINT => {
            unsafe {
                let mut paint = PAINTSTRUCT::default();
                let hdc = BeginPaint(hwnd, &mut paint);
                paint_background(hwnd, hdc);
                let _ = EndPaint(hwnd, &paint);
            }
            LRESULT(0)
        }
        WM_SETFOCUS => {
            if let Some(controller) = controller() {
                unsafe {
                    let _ = controller.MoveFocus(COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC);
                }
            }
            LRESULT(0)
        }
        WM_DESTROY => {
            unsafe { PostQuitMessage(0) };
            LRESULT(0)
        }
        _ => unsafe { DefWindowProcW(hwnd, msg, wparam, lparam) },
    }
}

fn controller() -> Option<ICoreWebView2Controller> {
    VIEW.try_with(|v| v.try_borrow().ok()?.as_ref().map(|view| view.controller.clone()))
        .ok()
        .flatten()
}

/// Sizes the window to cover every display, places the page on the main display, and draws the background around it.
fn lay_out(hwnd: HWND) {
    unsafe {
        let left = GetSystemMetrics(SM_XVIRTUALSCREEN);
        let top = GetSystemMetrics(SM_YVIRTUALSCREEN);
        let (width, height) = (GetSystemMetrics(SM_CXVIRTUALSCREEN), GetSystemMetrics(SM_CYVIRTUALSCREEN));
        let screen = RECT {
            left,
            top,
            right: left + width,
            bottom: top + height,
        };
        let main = MonitorFromPoint(POINT::default(), MONITOR_DEFAULTTOPRIMARY);
        let mut info = MONITORINFO {
            cbSize: std::mem::size_of::<MONITORINFO>() as u32,
            ..Default::default()
        };
        let display = if GetMonitorInfoW(main, &mut info).as_bool() {
            info.rcMonitor
        } else {
            screen
        };
        let (mut dpi_x, mut dpi_y) = (0, 0);
        let scale = match GetDpiForMonitor(main, MDT_EFFECTIVE_DPI, &mut dpi_x, &mut dpi_y) {
            Ok(()) if dpi_x > 0 => f64::from(dpi_x) / 96.0,
            _ => 1.0,
        };
        // In the window's coordinates, which start at the screen's top left corner.
        let display = RECT {
            left: display.left - left,
            top: display.top - top,
            right: display.right - left,
            bottom: display.bottom - top,
        };
        let page = layout::page_rect(display, scale);
        let (background_width, background_height, background) = layout::background(width, height, display, page, scale);
        let _ = LAYOUT.try_with(|l| {
            if let Ok(mut l) = l.try_borrow_mut() {
                *l = Some(Layout {
                    page,
                    scale,
                    background_width,
                    background_height,
                    background,
                });
            }
        });
        let _ = SetWindowPos(hwnd, Some(HWND_TOPMOST), left, top, width, height, SWP_NOACTIVATE);
        if let Some(controller) = controller() {
            let _ = place_page(&controller);
        }
        let _ = InvalidateRect(Some(hwnd), None, false);
    }
}

/// Puts the page where the layout says, rendered at the main display's scaling: the window spans every display, so
/// WebView2 would otherwise pick the scaling of whichever display holds most of it.
fn place_page(controller: &ICoreWebView2Controller) -> windows_core::Result<()> {
    let Some((page, scale)) = LAYOUT
        .try_with(|l| l.try_borrow().ok()?.as_ref().map(|l| (l.page, l.scale)))
        .ok()
        .flatten()
    else {
        return Ok(());
    };
    unsafe {
        if let Ok(scaled) = controller.cast::<ICoreWebView2Controller3>() {
            let _ = scaled.SetShouldDetectMonitorScaleChanges(false);
            let _ = scaled.SetRasterizationScale(scale);
        }
        controller.SetBounds(page)
    }
}

fn paint_background(hwnd: HWND, hdc: HDC) {
    let _ = LAYOUT.try_with(|l| {
        let Ok(l) = l.try_borrow() else { return };
        let Some(l) = l.as_ref() else { return };
        let mut client = RECT::default();
        unsafe {
            if GetClientRect(hwnd, &mut client).is_err() {
                return;
            }
            let info = BITMAPINFO {
                bmiHeader: BITMAPINFOHEADER {
                    biSize: std::mem::size_of::<BITMAPINFOHEADER>() as u32,
                    biWidth: l.background_width,
                    // Negative: rows from the top.
                    biHeight: -l.background_height,
                    biPlanes: 1,
                    biBitCount: 32,
                    biCompression: BI_RGB.0,
                    ..Default::default()
                },
                ..Default::default()
            };
            SetStretchBltMode(hdc, HALFTONE);
            let _ = SetBrushOrgEx(hdc, 0, 0, None);
            StretchDIBits(
                hdc,
                0,
                0,
                client.right,
                client.bottom,
                0,
                0,
                l.background_width,
                l.background_height,
                Some(l.background.as_ptr().cast()),
                &info,
                DIB_RGB_COLORS,
                SRCCOPY,
            );
        }
    });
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
        let hwnd = CreateWindowExW(
            WS_EX_TOPMOST,
            class,
            w!("Fleet"),
            WS_POPUP | WS_CLIPCHILDREN,
            0,
            0,
            0,
            0,
            None,
            None,
            Some(instance.into()),
            None,
        )?;
        lay_out(hwnd);
        let _ = ShowWindow(hwnd, SW_SHOW);
        let _ = SetForegroundWindow(hwnd);
        let _ = SetFocus(Some(hwnd));
        Ok(hwnd)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn pdf_viewer_cannot_save_or_print() {
        for item in [
            COREWEBVIEW2_PDF_TOOLBAR_ITEMS_SAVE,
            COREWEBVIEW2_PDF_TOOLBAR_ITEMS_SAVE_AS,
            COREWEBVIEW2_PDF_TOOLBAR_ITEMS_PRINT,
        ] {
            assert!(PDF_TOOLBAR_HIDDEN.contains(item), "{item:?}");
        }
    }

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
        let none = Modifiers::default();
        let ctrl = Modifiers { ctrl: true, ..none };
        let alt = Modifiers { left_alt: true, ..none };
        let alt_gr = Modifiers {
            ctrl: true,
            alt_gr: true,
            ..none
        };
        assert!(key_allowed(0x09, none));
        assert!(key_allowed(0x08, none));
        assert!(key_allowed(0xE5, none), "IME");
        assert!(!key_allowed(0x09, ctrl), "Ctrl+Tab");
        assert!(!key_allowed(0x70, none), "F1");
        assert!(key_allowed(0x56, ctrl), "Ctrl+V");
        assert!(!key_allowed(0x50, ctrl), "Ctrl+P");
        assert!(!key_allowed(0x52, ctrl), "Ctrl+R");
        assert!(!key_allowed(0x73, alt), "Alt+F4");
        assert!(!key_allowed(0x25, alt), "Alt+Left");
        assert!(key_allowed(0x51, alt_gr), "AltGr+Q types @ on German layouts");
        assert!(!key_allowed(0x73, alt_gr), "AltGr+F4");
        let ctrl_shift = Modifiers { shift: true, ..ctrl };
        assert!(!key_allowed(0x43, ctrl_shift), "Ctrl+Shift+C");
        assert!(!key_allowed(0x49, ctrl_shift), "Ctrl+Shift+I");
        assert!(key_allowed(0x5A, ctrl_shift), "Ctrl+Shift+Z redoes");
    }

    #[test]
    fn navigation_from_allowed_pages() {
        let allowed = vec!["https://login.microsoftonline.com".to_string()];
        // A federated IdP the IdP redirects to, or sends the view to from its script.
        assert!(may_navigate(&allowed, &[], "https://adfs.example.com/adfs/ls", false, true));
        assert!(may_navigate(&allowed, &[], "https://adfs.example.com/adfs/ls", false, false));
        // A link the end user clicks doesn't leave the allowed and learned origins.
        assert!(!may_navigate(&allowed, &[], "https://www.example.com/help", true, false));
        let learned = vec!["https://adfs.example.com".to_string()];
        assert!(may_navigate(&allowed, &learned, "https://adfs.example.com/adfs/ls?x", true, false));
        assert!(!may_navigate(&allowed, &[], "http://adfs.example.com/", false, true), "https only");
        assert!(!may_navigate(&allowed, &[], "file:///C:/Windows/System32/cmd.exe", false, true));
    }

    #[test]
    fn origins() {
        assert_eq!(origin_of("https://fleet.example.com/login"), "https://fleet.example.com");
        assert_eq!(origin_of("https://fleet.example.com"), "https://fleet.example.com");
        assert_eq!(origin_of("https://fleet.example.com:8443/x/y"), "https://fleet.example.com:8443");
        assert_eq!(origin_of("https://fleet.example.com?token=x"), "https://fleet.example.com");
        assert_eq!(origin_of("https://user:secret@idp.example.com/sso"), "https://idp.example.com");
        assert_eq!(origin_of("mailto:jane@example.com"), "mailto:");
        assert_eq!(origin_of("data:text/html,<p>x"), "data:");
        assert_eq!(origin_of(""), "");
        for no_host in ["https://?x", "https://user@/x", "https:///x"] {
            assert_eq!(origin_of(no_host), "", "{no_host}");
        }
    }
}
