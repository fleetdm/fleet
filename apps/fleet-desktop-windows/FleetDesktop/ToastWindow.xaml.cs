using System;
using System.Diagnostics;
using System.Globalization;
using System.Runtime.InteropServices;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Threading;
using Microsoft.Web.WebView2.Core;
using static FleetDesktop.NativeMethods;

namespace FleetDesktop;

/// <summary>
/// A borderless, topmost, non-activating toast anchored bottom-right, hosting a WebView2 on a rounded card. <see cref="Displayed"/> fires
/// when it reaches the screen, <see cref="Finished"/> when it is gone — or immediately, with a failure, if it never appeared. Each fires
/// once. Port of ToastWindow.swift.
///
/// The window is created on screen cloaked (and click-through) so WebView2 can initialize and paint before anything is visible, and is
/// sized to the page before it's uncloaked. Nothing is shown before first paint, and a toast the user never saw is never reported as
/// displayed.
/// </summary>
public partial class ToastWindow : Window
{
    // ---- Layout ----

    /// <summary>Matches the Figma update card, in device-independent pixels.</summary>
    private const double CardWidth = 525;
    private const double CardHeight = 318;

    /// <summary>Gap from the screen's working area.</summary>
    private const double ScreenMargin = 16;

    /// <summary>Smallest card worth showing. The maximum is the working area less margins, computed per screen.</summary>
    private const double MinCardHeight = 200;

    // ---- Timeouts ----

    /// <summary>Only covers a page that connects then never renders; real network failures are reported by the navigation events long
    /// before this.</summary>
    public static readonly TimeSpan LoadTimeout = TimeSpan.FromSeconds(30);

    /// <summary>Safety net, not the expected way to close: that's the page's dismiss action. Without it a page that never sends
    /// <c>dismiss</c> leaves an undismissable window.</summary>
    public static readonly TimeSpan DisplayTimeout = TimeSpan.FromSeconds(600);

    /// <summary>Last resort, in case a wedged WebView2 means neither timeout above fires.</summary>
    public static readonly TimeSpan WatchdogLimit = LoadTimeout + DisplayTimeout + TimeSpan.FromSeconds(5);

    private static readonly TimeSpan ReadyGrace = TimeSpan.FromMilliseconds(1500);

    private const int BreakglassHotKeyId = 1;

    // ---- Bridge ----

    /// <summary>
    /// The page posts to <c>window.webkit.messageHandlers.fleetDesktop</c> — the WKWebView bridge the macOS app exposes. This shim provides
    /// the same object on WebView2, forwarding to <c>window.chrome.webview.postMessage</c>, so Fleet's notification page needs no
    /// platform-specific code.
    /// </summary>
    private const string BridgeShimScript = """
        (function () {
          var post = function (message) {
            try { window.chrome.webview.postMessage(message); } catch (e) {}
          };
          window.webkit = window.webkit || {};
          window.webkit.messageHandlers = window.webkit.messageHandlers || {};
          window.webkit.messageHandlers.fleetDesktop = { postMessage: post };
        })();
        """;

    /// <summary>
    /// Reports the document's content height whenever it changes, so a page listing an arbitrary number of items isn't clipped, and turns
    /// off scrolling on the document itself. Injected rather than left to the page, so it works without the page implementing anything.
    /// The page can still post <c>resize</c> itself. WebView2 also runs it in iframes, where it returns at once: only the top-level
    /// document sizes the window.
    /// </summary>
    private const string AutoSizeScript = """
        (function () {
          if (window !== window.top) { return; }
          var last = 0;
          function report() {
            if (!document.body) { return; }
            var height = Math.ceil(document.body.scrollHeight);
            if (!height || Math.abs(height - last) < 2) { return; }
            last = height;
            window.chrome.webview.postMessage({ v: 1, action: "resize", payload: { height: height } });
          }
          function init() {
            // The window is sized to the page, so the document has nothing to scroll, unless the card is capped at the screen's height
            // (see SetPageScrolls).
            document.documentElement.style.overflow = "hidden";
            if (window.ResizeObserver && document.body) {
              new ResizeObserver(report).observe(document.body);
            }
            window.addEventListener("load", report);
            report();
          }
          if (document.readyState === "loading") {
            document.addEventListener("DOMContentLoaded", init);
          } else {
            init();
          }
        })();
        """;

    /// <summary>Classifies the loaded document as empty, an error page, or usable.</summary>
    private static string ContentProbe => $$"""
        (function () {
          if (!document.body || document.body.children.length === 0) { return "empty"; }
          var text = document.body.innerText || "";
          return {{FleetErrorPage.MatchesExpression}} ? "error" : "ok";
        })();
        """;

    // ---- State ----

    private readonly Uri _url;

    /// <summary>Confines the toast to the origin of the URL it loads.</summary>
    private readonly ToastPolicy _policy;

    private IntPtr _hwnd;
    private HwndSource? _source;
    private bool _coreReady;
    private bool _didDisplay;
    private bool _didFinish;

    /// <summary>The page signalled <c>ready</c>, or navigation finished and the grace period lapsed.</summary>
    private bool _hasPainted;

    private bool _hotKeyRegistered;

    /// <summary>Set once the toast is shown: from then on it stays on the screen it appeared on.</summary>
    private bool _screenChosen;

    private double _cardHeightDip = CardHeight;
    private bool _pageScrolls;
    private int? _pendingStatusCode;
    private string? _pendingNavigationUri;

    private DispatcherTimer? _loadDeadline;
    private DispatcherTimer? _readyGrace;
    private DispatcherTimer? _displayDeadline;

    /// <summary>Fires once, when the toast is on screen.</summary>
    internal event Action? Displayed;

    /// <summary>Fires once, when the toast is gone or has failed before appearing.</summary>
    internal event Action<ToastOutcome>? Finished;

    public ToastWindow(Uri url)
    {
        InitializeComponent();
        _url = url;
        _policy = new ToastPolicy(url);
        ApplyTheme(WindowsTheme.IsDarkMode());
    }

    // ---- Presenting -------------------------------------------------------------

    /// <summary>Puts the (invisible) window on screen, loads the page, and arms the load deadline.</summary>
    public void Present()
    {
        _hwnd = new WindowInteropHelper(this).EnsureHandle();
        _source = HwndSource.FromHwnd(_hwnd);
        _source?.AddHook(WndProc);

        // Non-activating until it is shown, so appearing never steals focus; tool window so it stays out of Alt+Tab; click-through until it
        // is visible, so an invisible window never swallows clicks meant for whatever is underneath.
        var exStyle = GetWindowLongPtrW(_hwnd, GWL_EXSTYLE).ToInt64();
        exStyle |= WS_EX_TRANSPARENT | WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW | WS_EX_TOPMOST;
        SetWindowLongPtrW(_hwnd, GWL_EXSTYLE, new IntPtr(exStyle));
        // Cloaked rather than hidden: DWM still composes a cloaked window, so WebView2 loads and paints as if it were on screen.
        // Not alpha 0: WPF strips WS_EX_LAYERED unless AllowsTransparency is set, and a window with AllowsTransparency can't host WebView2.
        SetCloaked(true);
        WindowsTheme.ApplyRoundedCorners(_hwnd);

        Anchor();
        Show();

        _ = InitializeWebViewAsync();

        // Until displayed, not until painted: sizing the card runs between the two, and a stalled sizing script would otherwise leave
        // the toast cloaked, holding the notification lock until the watchdog.
        _loadDeadline = After(LoadTimeout, () =>
        {
            if (_didDisplay) return;
            Finish(new ToastOutcome.LoadFailed($"Page did not render within {(int)LoadTimeout.TotalSeconds}s."));
        });
    }

    private async Task InitializeWebViewAsync()
    {
        try
        {
            var env = await WebViewProfiles.CreateEnvironmentAsync("WebView2Notify").ConfigureAwait(true);
            await WebView.EnsureCoreWebView2Async(env).ConfigureAwait(true);

            var core = WebView.CoreWebView2;
            var settings = core.Settings;
            settings.AreDefaultContextMenusEnabled = false;
            settings.AreDevToolsEnabled = false;
            settings.IsStatusBarEnabled = false;
            settings.IsZoomControlEnabled = false;
            settings.AreHostObjectsAllowed = false;
            settings.IsPasswordAutosaveEnabled = false;
            settings.IsGeneralAutofillEnabled = false;
            settings.AreBrowserAcceleratorKeysEnabled = false;
            // Failures are classified and reported by the app; an error page would be mistaken for content.
            settings.IsBuiltInErrorPageEnabled = false;
            settings.IsWebMessageEnabled = true;

            await core.AddScriptToExecuteOnDocumentCreatedAsync(BridgeShimScript).ConfigureAwait(true);
            await core.AddScriptToExecuteOnDocumentCreatedAsync(AutoSizeScript).ConfigureAwait(true);

            core.WebMessageReceived += OnWebMessageReceived;
            core.NavigationStarting += OnNavigationStarting;
            core.NavigationCompleted += OnNavigationCompleted;
            core.NewWindowRequested += OnNewWindowRequested;
            core.WebResourceResponseReceived += OnWebResourceResponseReceived;

            _coreReady = true;
            core.Navigate(_url.AbsoluteUri);
        }
        catch (Exception ex)
        {
            NotifyLog.Warn($"WebView2 initialization failed: {ex.Message}");
            Finish(new ToastOutcome.LoadFailed("The WebView2 runtime is unavailable."));
        }
    }

    /// <summary>Anchors the card bottom-right on the toast's screen (see <see cref="ToastMonitor"/>), sized in that screen's physical
    /// pixels. The window is taller than the page by the card's border, so the page gets the full height it asked for.</summary>
    private void Anchor()
    {
        var (work, scale) = ToastMonitor();
        var width = (int)Math.Round(CardWidth * scale);
        // Rounded up: a fraction of a pixel short would clip the bottom of the page.
        var height = (int)Math.Ceiling((_cardHeightDip + CardBorderHeight) * scale);
        var margin = (int)Math.Round(ScreenMargin * scale);
        var x = work.Right - width - margin;
        var y = work.Bottom - height - margin;
        SetWindowPos(_hwnd, HWND_TOPMOST, x, y, width, height, SWP_NOACTIVATE);
    }

    /// <summary>Working area (physical pixels) and DPI scale of the toast's screen: the one under the cursor, where the user is actually
    /// looking, until the toast is shown; then the one it's on, so a resize after the page changes height never moves it to another
    /// screen.</summary>
    private (RECT Work, double Scale) ToastMonitor()
    {
        IntPtr monitor;
        if (_screenChosen)
        {
            monitor = MonitorFromWindow(_hwnd, MONITOR_DEFAULTTONEAREST);
        }
        else
        {
            GetCursorPos(out var cursor);
            monitor = MonitorFromPoint(cursor, MONITOR_DEFAULTTOPRIMARY);
        }
        var info = new MONITORINFO { cbSize = Marshal.SizeOf<MONITORINFO>() };
        if (!GetMonitorInfoW(monitor, ref info))
        {
            info.rcWork = new RECT { Left = 0, Top = 0, Right = 1280, Bottom = 720 };
        }
        var scale = 1.0;
        try
        {
            if (GetDpiForMonitor(monitor, MDT_EFFECTIVE_DPI, out var dpiX, out _) == 0 && dpiX > 0)
            {
                scale = dpiX / 96.0;
            }
        }
        catch
        {
            // Pre-8.1 builds: assume 100%.
        }
        return (info.rcWork, scale);
    }

    /// <summary>Makes the toast visible: clickable, uncloaked, hotkey on.</summary>
    private void ShowToast()
    {
        if (_didDisplay || _didFinish) return;
        _didDisplay = true;
        CancelTimers();

        // From now on a click activates it, so the page gets the keyboard, as the macOS panel becomes key on a click. It is already shown,
        // without activation, so dropping WS_EX_NOACTIVATE doesn't take focus by itself.
        var exStyle = GetWindowLongPtrW(_hwnd, GWL_EXSTYLE).ToInt64();
        SetWindowLongPtrW(_hwnd, GWL_EXSTYLE, new IntPtr(exStyle & ~(WS_EX_TRANSPARENT | WS_EX_NOACTIVATE)));
        Anchor();
        _screenChosen = true;
        SetCloaked(false);

        // Cmd+Shift+X on macOS; Ctrl+Shift+X here. Registered only while the toast is up, since it takes the shortcut from every other app
        // for that time. Fails if another app already holds it; the toast still works, it just loses the breakglass.
        _hotKeyRegistered = RegisterHotKey(_hwnd, BreakglassHotKeyId, MOD_CONTROL | MOD_SHIFT | MOD_NOREPEAT, VK_X);
        if (!_hotKeyRegistered)
        {
            NotifyLog.Warn($"breakglass hotkey unavailable (error {Marshal.GetLastWin32Error()})");
        }

        NotifyLog.Info("toast displayed");
        Displayed?.Invoke();

        _displayDeadline = After(DisplayTimeout, () => HideAndFinish(new ToastOutcome.TimedOut()));
    }

    private void SetCloaked(bool cloaked)
    {
        var value = cloaked ? 1 : 0;
        var hr = DwmSetWindowAttribute(_hwnd, DWMWA_CLOAK, ref value, sizeof(int));
        if (hr != 0)
        {
            NotifyLog.Warn($"DWMWA_CLOAK {value} failed (0x{hr:X8})");
        }
    }

    /// <summary>Applies the page's height before the toast is shown. The page's own report usually lands just after <c>ready</c>; without
    /// this the card would appear at its default height and then snap to the page's.</summary>
    private async Task FitToPageAsync()
    {
        try
        {
            var result = await WebView.CoreWebView2.ExecuteScriptAsync("Math.ceil(document.body ? document.body.scrollHeight : 0)")
                .ConfigureAwait(true);
            if (double.TryParse(result, NumberStyles.Float, CultureInfo.InvariantCulture, out var height) && height > 0)
            {
                Resize(height);
            }
        }
        catch
        {
            // Keeps the current size; the page's own report still resizes it.
        }
        // The WebView's child window takes the new size in the layout pass: run it now, not after the reveal.
        UpdateLayout();
    }

    // ---- Finishing --------------------------------------------------------------

    /// <summary>For outcomes after the toast was shown: it leaves the screen before the outcome is reported.</summary>
    private void HideAndFinish(ToastOutcome outcome)
    {
        if (_didFinish) return;
        if (_didDisplay)
        {
            // Cloaked first, so DWM drops the whole window in one frame. Hide alone takes the page away before the window, and on a slow
            // device the empty card stays on screen for a moment.
            SetCloaked(true);
            try { Hide(); } catch { }
        }
        Finish(outcome);
    }

    /// <summary>Single exit point, guarded so nothing reports twice.</summary>
    private void Finish(ToastOutcome outcome)
    {
        if (_didFinish) return;
        _didFinish = true;
        CancelTimers();
        Teardown();
        Finished?.Invoke(outcome);
    }

    private void CancelTimers()
    {
        _loadDeadline?.Stop();
        _readyGrace?.Stop();
        _displayDeadline?.Stop();
        _loadDeadline = null;
        _readyGrace = null;
        _displayDeadline = null;
    }

    private void Teardown()
    {
        if (_hotKeyRegistered)
        {
            UnregisterHotKey(_hwnd, BreakglassHotKeyId);
            _hotKeyRegistered = false;
        }
        try
        {
            if (_coreReady) WebView.CoreWebView2.Stop();
        }
        catch
        {
            // Already gone.
        }
    }

    private static DispatcherTimer After(TimeSpan delay, Action action)
    {
        var timer = new DispatcherTimer { Interval = delay };
        timer.Tick += (_, _) =>
        {
            timer.Stop();
            action();
        };
        timer.Start();
        return timer;
    }

    // ---- Theme -----------------------------------------------------------------

    /// <summary>White card in light mode, dark grey in dark mode, with a hairline rim. The dark rim is stronger on purpose: against a dark
    /// desktop the shadow is invisible, so the rim is the only thing separating the card.</summary>
    private void ApplyTheme(bool dark)
    {
        var fill = dark ? Color.FromRgb(0x29, 0x29, 0x29) : Colors.White;
        var rim = dark ? Color.FromArgb(0x3D, 0xFF, 0xFF, 0xFF) : Color.FromArgb(0x29, 0x00, 0x00, 0x00);
        Background = new SolidColorBrush(fill);
        Card.Background = new SolidColorBrush(fill);
        Card.BorderBrush = new SolidColorBrush(rim);
        // Shows through until the page paints, and behind a page with a transparent body.
        WebView.DefaultBackgroundColor = System.Drawing.Color.FromArgb(fill.R, fill.G, fill.B);
    }

    // ---- Resizing ---------------------------------------------------------------

    /// <summary>Top plus bottom border of the card, which insets the WebView: WPF can't draw over a WebView2.</summary>
    private double CardBorderHeight => Card.BorderThickness.Top + Card.BorderThickness.Bottom;

    /// <summary>Applies a requested content height (CSS pixels, which match DIPs), keeping the toast anchored bottom-right.</summary>
    private void Resize(double requested)
    {
        var (work, scale) = ToastMonitor();
        var height = ToastPolicy.ClampPageHeight(requested, work.Height / scale, ScreenMargin, CardBorderHeight, MinCardHeight);
        SetPageScrolls(height < requested - 0.5);
        // The observer fires again after we resize the view, so ignoring an unchanged height is what stops that becoming a feedback loop.
        if (Math.Abs(height - _cardHeightDip) <= 0.5) return;
        NotifyLog.Debug($"resizing card to {(int)height}dip (requested {(int)requested})");
        _cardHeightDip = height;
        Anchor();
    }

    /// <summary>A page taller than the screen gets a capped card, so its document scrolls again; otherwise the rest would be cut
    /// off.</summary>
    private async void SetPageScrolls(bool scrolls)
    {
        if (scrolls == _pageScrolls) return;
        _pageScrolls = scrolls;
        try
        {
            await WebView.CoreWebView2.ExecuteScriptAsync(
                $"document.documentElement.style.overflow = \"{(scrolls ? "auto" : "hidden")}\";").ConfigureAwait(true);
        }
        catch
        {
            // The page is gone or the toast is closing.
        }
    }

    // ---- JS bridge --------------------------------------------------------------

    /// <summary>Receives the page's <c>postMessage</c> calls. Unknown actions and a missing <c>payload</c> are tolerated, so a newer page
    /// keeps working against an older binary. Only the top-level document reaches this handler; iframes post to their own, separate
    /// channel, so an embedded doc or OAuth widget can't claim the primary action or dismiss the toast.</summary>
    private void OnWebMessageReceived(object? sender, CoreWebView2WebMessageReceivedEventArgs e)
    {
        if (!_policy.IsTrusted(e.Source))
        {
            NotifyLog.Warn("bridge: dropped message from an untrusted origin");
            return;
        }

        string json;
        try
        {
            json = e.WebMessageAsJson;
        }
        catch
        {
            json = "";
        }

        switch (ToastPolicy.ParseMessage(json))
        {
            case ToastMessage.Ready:
                MarkPainted();
                break;
            case ToastMessage.Primary primary:
                HideAndFinish(new ToastOutcome.PrimaryAction(primary.Id));
                break;
            case ToastMessage.Dismiss dismiss:
                HideAndFinish(new ToastOutcome.Dismissed(dismiss.Reason));
                break;
            case ToastMessage.Error error:
                Finish(new ToastOutcome.ContentError(error.Message));
                break;
            case ToastMessage.Resize resize:
                Resize(resize.Height);
                break;
            case ToastMessage.Log { Message: { } text }:
                NotifyLog.Debug($"page: {text}");
                break;
            case ToastMessage.Unknown unknown:
                NotifyLog.Debug($"bridge: ignoring unknown action {unknown.Action}");
                break;
            case null:
                NotifyLog.Debug("bridge: dropped malformed message");
                break;
        }
    }

    // ---- Navigation -------------------------------------------------------------

    /// <summary>Confines the toast to the origin it was opened with. A chromeless window with no address bar must never end up somewhere
    /// the user can't identify, so link clicks go to the browser and anything else is refused.</summary>
    private void OnNavigationStarting(object? sender, CoreWebView2NavigationStartingEventArgs e)
    {
        switch (_policy.OnNavigationStarting(e.Uri, e.IsUserInitiated))
        {
            case ToastNavigation.Allow:
                _pendingNavigationUri = e.Uri;
                // The new document starts with its scrolling off (AutoSizeScript), so a capped card must turn it back on.
                _pageScrolls = false;
                return;
            case ToastNavigation.OpenExternal:
                e.Cancel = true;
                OpenExternal(new Uri(e.Uri));
                return;
            default:
                e.Cancel = true;
                NotifyLog.Debug("blocked a navigation");
                return;
        }
    }

    /// <summary>No <c>window.open</c> from a notification.</summary>
    private void OnNewWindowRequested(object? sender, CoreWebView2NewWindowRequestedEventArgs e)
    {
        e.Handled = true;
        if (ToastPolicy.NewWindowTarget(e.Uri) is { } uri)
        {
            OpenExternal(uri);
        }
    }

    private static void OpenExternal(Uri uri)
    {
        try
        {
            Process.Start(new ProcessStartInfo { FileName = uri.AbsoluteUri, UseShellExecute = true });
        }
        catch
        {
            // Best-effort.
        }
    }

    /// <summary>Captures the main document's status for runtimes too old to report it on
    /// <see cref="CoreWebView2NavigationCompletedEventArgs.HttpStatusCode"/>.</summary>
    private void OnWebResourceResponseReceived(object? sender, CoreWebView2WebResourceResponseReceivedEventArgs e)
    {
        try
        {
            if (e.Request?.Method != "GET") return;
            if (!string.Equals(e.Request.Uri, _pendingNavigationUri, StringComparison.Ordinal)) return;
            _pendingStatusCode = e.Response?.StatusCode;
        }
        catch
        {
            // Ignore malformed events.
        }
    }

    /// <summary>
    /// Navigation finished. A React page mounts after this fires, which is why <c>ready</c> is preferred. Wait a grace period for it, then
    /// show anyway so a page that doesn't use the bridge still appears.
    /// </summary>
    private async void OnNavigationCompleted(object? sender, CoreWebView2NavigationCompletedEventArgs e)
    {
        if (_hasPainted || _didFinish) return;

        var status = TryGetHttpStatus(e) ?? _pendingStatusCode;
        _pendingStatusCode = null;

        var isCancelled = e.WebErrorStatus == CoreWebView2WebErrorStatus.OperationCanceled;
        switch (ToastPolicy.OnNavigationCompleted(e.IsSuccess, isCancelled, status, e.WebErrorStatus.ToString()))
        {
            case ToastLoad.Ignore:
                return;
            case ToastLoad.Fail fail:
                NotifyLog.Debug($"navigation failed: {fail.Outcome}");
                Finish(fail.Outcome);
                return;
        }

        // Finishing is not proof there is anything worth showing (see ToastPolicy.FromProbe).
        NotifyLog.Debug("navigation finished; checking the document has content");
        string probe;
        try
        {
            probe = await WebView.CoreWebView2.ExecuteScriptAsync(ContentProbe);
        }
        catch
        {
            probe = "";
        }
        if (_hasPainted || _didFinish) return;

        if (ToastPolicy.FromProbe(probe) is { } outcome)
        {
            Finish(outcome);
            return;
        }

        NotifyLog.Debug("document has content; waiting up to 1.5s for a ready message");
        _readyGrace = After(ReadyGrace, MarkPainted);
    }

    private static int? TryGetHttpStatus(CoreWebView2NavigationCompletedEventArgs e)
    {
        try
        {
            var status = e.HttpStatusCode;
            return status > 0 ? status : null;
        }
        catch
        {
            // Runtime predates the property.
            return null;
        }
    }

    /// <summary>The page has rendered: size the card to it, then show it, if it isn't up already.</summary>
    private async void MarkPainted()
    {
        if (_hasPainted) return;
        _hasPainted = true;
        _readyGrace?.Stop();
        _readyGrace = null;
        await FitToPageAsync();
        ShowToast();
    }

    // ---- Breakglass -------------------------------------------------------------

    private IntPtr WndProc(IntPtr hwnd, int msg, IntPtr wParam, IntPtr lParam, ref bool handled)
    {
        if (msg == WM_HOTKEY && wParam.ToInt32() == BreakglassHotKeyId)
        {
            handled = true;
            HideAndFinish(new ToastOutcome.Dismissed("breakglass"));
        }
        return IntPtr.Zero;
    }

    protected override void OnClosing(System.ComponentModel.CancelEventArgs e)
    {
        // Nothing closes the toast but its own outcome handling.
        e.Cancel = !_didFinish;
        base.OnClosing(e);
    }
}
