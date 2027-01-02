using System;
using System.Diagnostics;
using System.Diagnostics.CodeAnalysis;
using System.Net.Http;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Input;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Threading;
using Microsoft.Web.WebView2.Core;
using Microsoft.Win32;

namespace FleetDesktop;

/// <summary>
/// WebView2-backed browser window. Port of BrowserWindow.swift.
///
/// Lifecycle:
///   var w = new MainWindow();
///   w.Preload(uri);   // starts loading before the window is shown
///   w.Show();         // brings the window forward (loading overlay shown until page loads)
///
/// Closing the window exits the app, like quitting it on macOS.
/// </summary>
[SuppressMessage("Design", "CA1001", Justification = "WPF doesn't dispose windows; the WebView closes itself with its window.")]
public partial class MainWindow : Window
{
    /// <summary>Window title shown in the title bar.</summary>
    public const string WindowTitle = "Fleet Desktop";

    /// <summary>Follows no redirects: used to read the transparency endpoint's <c>Location</c> header instead of following it.</summary>
    private static readonly HttpClient NoRedirectHttp = new(new SocketsHttpHandler
    {
        AllowAutoRedirect = false,
        PooledConnectionLifetime = TimeSpan.FromMinutes(2),
    })
    {
        Timeout = TimeSpan.FromSeconds(30),
    };

    /// <summary>Raised when a navigation error occurs (network or expired-token error page).</summary>
    public event Action? NavigationError;

    /// <summary>Raised each time the window is brought forward (used to kick a token refresh).</summary>
    public event Action? WindowShown;

    /// <summary>Navigation policy and SSO flow state. Its <see cref="NavigationPolicy.Home"/> is the Fleet device page.</summary>
    private readonly NavigationPolicy _policy = new();
    private bool _coreReady;
    private bool _browserExited;
    private int? _pendingStatusCode;
    private bool _pendingBrowserErrorPage;
    private string? _pendingNavigationUri;
    private string? _failedNavigationUri;
    private bool _lastLoadRejected;

    private readonly PostLoadScript _postLoadScript = new();

    public MainWindow()
    {
        InitializeComponent();
        Title = WindowTitle;
        CommandBindings.Add(new CommandBinding(NavigationCommands.Refresh, (_, _) => ReloadCurrent()));
        InputBindings.Add(new KeyBinding(NavigationCommands.Refresh, Key.F5, ModifierKeys.None));
        InputBindings.Add(new KeyBinding(NavigationCommands.Refresh, Key.R, ModifierKeys.Control));

        WindowPlacement.FitDefaultSize(this);
        WindowPlacement.Restore(this);
        ApplyTheme(WindowsTheme.IsDarkMode());
        SystemEvents.UserPreferenceChanged += OnUserPreferenceChanged;
    }

    /// <summary>Start loading the URL in the WebView without showing the window.</summary>
    public void Preload(Uri url)
    {
        _policy.Home = url;
        // WebView2 needs a parent HWND before it can initialize. Creating the handle now lets the page start loading before the window
        // is shown.
        new WindowInteropHelper(this).EnsureHandle();
        _ = InitializeWebViewAsync();
    }

    /// <summary>Reload whatever page is currently shown.</summary>
    public void ReloadCurrent()
    {
        if (_coreReady)
        {
            WebView.CoreWebView2.Reload();
        }
    }

    /// <summary>Navigate the WebView to a new URL (e.g. after token refresh).</summary>
    public void Reload(Uri url)
    {
        _policy.Home = url;
        if (_coreReady)
        {
            WebView.CoreWebView2.Navigate(url.AbsoluteUri);
        }
        // else: InitializeWebViewAsync navigates to the latest Home once the core is up, so a Reload during initialization is not lost.
    }

    /// <summary>Reloads the device page on screen with a new token, or Home when the window is on something else.</summary>
    public void ReloadWithToken(string token)
    {
        if (_policy.Home is not { } home) return;
        var page = FleetUrls.WithToken(home, GetCurrentUri() ?? home, token) ?? FleetUrls.WithToken(home, home, token);
        if (page != null) Reload(page);
    }

    /// <summary>The user may be signing in to their IdP, so the page shouldn't be reloaded. False once the flow expires, or an abandoned
    /// sign-in would block reloads for good.</summary>
    public bool IsSigningIn => _policy.SsoFlowFresh;

    /// <summary>Token recovery ran out of retries. Shows the error page with Try again when the rejected load was the first one, which
    /// leaves the raw response as the window's only content, or a Try again, whose button would stay on a disabled "Connecting...". A
    /// rejection after a page has loaded, such as a firewall's 403 page, stays on screen.</summary>
    public void OnTokenRecoveryGaveUp()
    {
        if (!_lastLoadRejected) return;
        if (LoadingOverlay.Visibility == Visibility.Visible || ErrorOverlay.Visibility == Visibility.Visible) ShowErrorOverlay();
    }

    /// <summary>
    /// Queue JavaScript to run once, the next time a Fleet-host page finishes loading, or after the sign-in if that page asks for one. Set
    /// this *before* calling <see cref="Preload"/> or <see cref="Reload"/>.
    /// </summary>
    public void RunOnNextLoad(string js)
    {
        _postLoadScript.Queue(js);
    }

    /// <summary>Update the taskbar overlay icon based on the failing-policy count. Set unconditionally each poll (like the macOS Dock
    /// badge) so the overlay survives taskbar recreation, e.g. an Explorer restart.</summary>
    public void SetBadge(int failingPoliciesCount)
    {
        if (TaskbarItemInfo == null)
        {
            TaskbarItemInfo = new System.Windows.Shell.TaskbarItemInfo();
        }
        if (failingPoliciesCount <= 0)
        {
            TaskbarItemInfo.Overlay = null;
            TaskbarItemInfo.Description = WindowTitle;
        }
        else
        {
            TaskbarItemInfo.Overlay = TaskbarBadge.Create(failingPoliciesCount);
            TaskbarItemInfo.Description = failingPoliciesCount == 1
                ? "1 failing policy"
                : $"{failingPoliciesCount} failing policies";
        }
    }

    /// <summary>Persists the window's position and size for the next launch.</summary>
    public void SavePlacement()
    {
        // Nothing to save until the window has been laid out at least once.
        if (ActualWidth > 0 && ActualHeight > 0)
        {
            WindowPlacement.Save(this);
        }
    }

    // ---- WebView2 init -------------------------------------------------------

    private async Task InitializeWebViewAsync()
    {
        try
        {
            var env = await WebViewProfiles.CreateEnvironmentAsync("WebView2").ConfigureAwait(true);
            await WebView.EnsureCoreWebView2Async(env).ConfigureAwait(true);

            var core = WebView.CoreWebView2;
            core.Settings.AreDefaultContextMenusEnabled = true;
            core.Settings.AreDevToolsEnabled = false;
            core.Settings.IsStatusBarEnabled = false;
            core.Settings.IsZoomControlEnabled = true;
            core.Settings.AreHostObjectsAllowed = false;
            core.Settings.IsScriptEnabled = true;
            // A failed load shows ErrorOverlay instead of WebView2's Edge-branded page.
            core.Settings.IsBuiltInErrorPageEnabled = false;
            // Nothing listens for web messages in this window; close the channel.
            core.Settings.IsWebMessageEnabled = false;
            // The profile is throwaway — never offer to save passwords or autofill data.
            core.Settings.IsPasswordAutosaveEnabled = false;
            core.Settings.IsGeneralAutofillEnabled = false;

            core.NavigationStarting += OnNavigationStarting;
            core.ContentLoading += (_, e) => _pendingBrowserErrorPage = e.IsErrorPage;
            core.NavigationCompleted += OnNavigationCompleted;
            core.NewWindowRequested += OnNewWindowRequested;
            core.WebResourceResponseReceived += OnWebResourceResponseReceived;
            core.ProcessFailed += OnProcessFailed;

            _coreReady = true;
            // Navigate to the *current* home URL — Reload() may have replaced it while the core was initializing (e.g. a fleet:// deep link
            // that arrived during startup).
            if (_policy.Home != null)
            {
                core.Navigate(_policy.Home.AbsoluteUri);
            }
        }
        catch (Exception ex)
        {
            Debug.WriteLine($"Fleet Desktop: WebView2 init failed: {ex}");
            // The installer adds the runtime when it's missing, but it can't when the device was offline during install, and the runtime
            // can be removed later.
            var message = ex is WebView2RuntimeNotFoundException
                ? "Fleet Desktop needs the Microsoft Edge WebView2 Runtime, which isn't installed on this computer.\n\n" +
                  "Download it from https://go.microsoft.com/fwlink/p/?LinkId=2124703, or ask your IT admin to install it, " +
                  "then open Fleet Desktop again."
                : $"Fleet Desktop couldn't start its browser component.\n\n{ex.Message}";
            MessageBox.Show(
                message,
                WindowTitle,
                MessageBoxButton.OK,
                MessageBoxImage.Error);
            Application.Current.Shutdown(2);
        }
    }

    // ---- Navigation handlers -------------------------------------------------

    private void OnNavigationStarting(object? sender, CoreWebView2NavigationStartingEventArgs e)
    {
        // Track the top-level navigation target so OnWebResourceResponseReceived can match the main-document response on runtimes
        // that don't report HttpStatusCode.
        _pendingNavigationUri = e.Uri;

        if (!Uri.TryCreate(e.Uri, UriKind.Absolute, out var uri))
        {
            e.Cancel = true;
            return;
        }
        var wasSigningIn = _policy.SsoFlowActive;
        var action = _policy.OnNavigationStarting(uri, e.IsRedirected, e.IsUserInitiated, GetCurrentHost());
        if (!wasSigningIn && _policy.SsoFlowActive)
        {
            _policy.OnSignInStarted(GetCurrentUri());
            _postLoadScript.OnSignInStarted();
        }
        if (action != NavigationAction.Allow) e.Cancel = true;
        Perform(action, uri);
    }

    /// <summary>Carries out a policy decision other than letting the navigation load.</summary>
    private void Perform(NavigationAction action, Uri uri)
    {
        switch (action)
        {
            case NavigationAction.LoadInView:
                WebView.CoreWebView2.Navigate(uri.AbsoluteUri);
                break;
            case NavigationAction.OpenTransparency:
                OpenTransparencyPage(uri);
                break;
            case NavigationAction.OpenExternal:
            case NavigationAction.LaunchAuthenticator:
                LaunchWithShell(uri);
                break;
            case NavigationAction.GoHome:
                NavigateHome();
                break;
            case NavigationAction.ShowError:
                ShowErrorOverlay();
                break;
            case NavigationAction.ReturnToSignInPage:
                WebView.CoreWebView2.Navigate(_policy.SignInPage!.AbsoluteUri);
                break;
        }
    }

    /// <summary>Returns the WebView to the Fleet device page. Used to recover from a stranded state (expired/abandoned SSO flow on an
    /// external page).</summary>
    private void NavigateHome()
    {
        if (_coreReady && _policy.Home != null)
        {
            WebView.CoreWebView2.Navigate(_policy.Home.AbsoluteUri);
        }
    }

    private async void OnNavigationCompleted(object? sender, CoreWebView2NavigationCompletedEventArgs e)
    {
        var status = TryGetHttpStatus(e) ?? _pendingStatusCode;
        _pendingStatusCode = null;
        var isBrowserErrorPage = _pendingBrowserErrorPage;
        _pendingBrowserErrorPage = false;

        var currentHost = GetCurrentHost();
        var isCancelled = e.WebErrorStatus == CoreWebView2WebErrorStatus.OperationCanceled;
        switch (_policy.OnNavigationCompleted(status, e.IsSuccess, isCancelled, currentHost, isBrowserErrorPage))
        {
            case LoadResult.TokenRejected:
                // No error overlay yet: token recovery reloads if the token rotated, and OnTokenRecoveryGaveUp decides if it gives up.
                _lastLoadRejected = true;
                NavigationError?.Invoke();
                return;
            case LoadResult.Cancelled:
                return;
            case LoadResult.Failed:
                _lastLoadRejected = false;
                ShowErrorOverlay();
                NavigationError?.Invoke();
                return;
        }

        _lastLoadRejected = false;
        HideErrorOverlay();

        Title = WindowTitle;
        if (LoadingOverlay.Visibility == Visibility.Visible)
        {
            await FadeOutAsync(LoadingOverlay, TimeSpan.FromMilliseconds(250));
        }

        // Never run scripts on IdP pages. WebView2 counts the next few seconds as a user gesture, so the page's own redirects would look
        // like clicks, and queued JS would be spent on an intermediate page before the real target finishes loading. The page can change
        // during each await, so check both the one that finished and the one on screen now.
        if (!_policy.IsFleetHost(currentHost) || !IsOnFleetPage) return;

        await CheckPageForErrorsAsync();

        if (IsOnFleetPage && _postLoadScript.Take() is { } js)
        {
            try
            {
                await WebView.CoreWebView2.ExecuteScriptAsync(js);
            }
            catch
            {
                // Best-effort — the page simply won't get the click.
            }
        }
    }

    /// <summary>Main-document HTTP status, on runtimes new enough to report it (112+).</summary>
    private static int? TryGetHttpStatus(CoreWebView2NavigationCompletedEventArgs e)
    {
        try
        {
            var status = e.HttpStatusCode;
            return status > 0 ? status : null;
        }
        catch
        {
            return null;
        }
    }

    /// <summary>URL of the document currently loaded in the WebView, or null.</summary>
    private Uri? GetCurrentUri()
    {
        var source = _coreReady ? WebView.CoreWebView2.Source : null;
        return Uri.TryCreate(source, UriKind.Absolute, out var uri) ? uri : null;
    }

    /// <summary>Host of the document currently loaded in the WebView. Empty before the first one, when the WebView is on
    /// about:blank.</summary>
    private string? GetCurrentHost() => GetCurrentUri()?.Host;

    /// <summary>A Fleet page is on screen and isn't leaving for a sign-in, which starts before the page changes.</summary>
    private bool IsOnFleetPage => !_policy.SsoFlowActive && _policy.IsFleetHost(GetCurrentHost());

    /// <summary>
    /// Shows the error page when the browser or the page's renderer process ends. The browser process takes the WebView control with it:
    /// any use of the control's core throws from then on, so clearing <see cref="_coreReady"/> keeps everything off it until Try again
    /// replaces it. A renderer can be recovered by navigating.
    /// </summary>
    private void OnProcessFailed(object? sender, CoreWebView2ProcessFailedEventArgs e)
    {
        switch (e.ProcessFailedKind)
        {
            case CoreWebView2ProcessFailedKind.BrowserProcessExited:
                _coreReady = false;
                _browserExited = true;
                break;
            case CoreWebView2ProcessFailedKind.RenderProcessExited:
                break;
            default:
                // WebView2 recovers from the others by itself.
                return;
        }
        Debug.WriteLine($"Fleet Desktop: WebView2 process failed: {e.ProcessFailedKind} ({e.Reason}, exit code {e.ExitCode})");
        _policy.ResetSsoFlow();
        ShowErrorOverlay();
    }

    /// <summary>Replaces the WebView control after its browser process ended, and loads Home in the new one.</summary>
    private void RecreateWebView()
    {
        _browserExited = false;
        RootGrid.Children.Remove(WebView);
        WebView.Dispose();
        // Hidden until a page loads, like the control it replaces, and first in the grid so the overlays stay above it.
        WebView = new Microsoft.Web.WebView2.Wpf.WebView2 { Visibility = Visibility.Hidden };
        RootGrid.Children.Insert(0, WebView);
        _ = InitializeWebViewAsync();
    }

    /// <summary>
    /// Captures HTTP status codes for the top-level document so we can detect 401/403 on token expiry with runtimes that predate
    /// NavigationCompleted.HttpStatusCode.
    /// </summary>
    private void OnWebResourceResponseReceived(object? sender, CoreWebView2WebResourceResponseReceivedEventArgs e)
    {
        try
        {
            if (e.Request?.Method != "GET") return;
            var uri = e.Request?.Uri;
            if (string.IsNullOrEmpty(uri)) return;
            // Filter to the main document: match the URI against the pending top-level navigation. Subresources (CSS/JS/images) have
            // different URIs so they're filtered out automatically.
            if (!string.Equals(uri, _pendingNavigationUri, StringComparison.Ordinal)) return;
            _pendingStatusCode = e.Response?.StatusCode;
        }
        catch
        {
            // Ignore malformed events.
        }
    }

    /// <summary>
    /// Fleet returns HTTP 200 with error HTML when a token expires. Check for a combination of error strings (2 of 3) to reduce
    /// false positives.
    /// </summary>
    private async Task CheckPageForErrorsAsync()
    {
        var js = $$"""
            (function() {
                var text = document.body ? document.body.innerText : '';
                return {{FleetErrorPage.MatchesExpression}} ? 'error' : 'ok';
            })();
            """;
        try
        {
            var result = await WebView.CoreWebView2.ExecuteScriptAsync(js);
            if (result != null && result.Contains("\"error\"", StringComparison.Ordinal))
            {
                NavigationError?.Invoke();
            }
        }
        catch
        {
            // Ignore — best-effort detection.
        }
    }

    private void OnNewWindowRequested(object? sender, CoreWebView2NewWindowRequestedEventArgs e)
    {
        e.Handled = true;
        if (!Uri.TryCreate(e.Uri, UriKind.Absolute, out var uri)) return;
        Perform(_policy.OnNewWindowRequested(uri), uri);
    }

    // ---- Transparency link ------------------------------------------------------

    /// <summary>
    /// Resolves the transparency endpoint's redirect natively and opens the destination in the default browser. Opening the endpoint itself
    /// in the browser would put the device token in its address bar and history. For the same reason only an absolute <c>Location</c> is
    /// opened: the server accepts a relative transparency URL and sends it verbatim, and resolving it against the endpoint would keep the
    /// token in the path.
    /// </summary>
    private async void OpenTransparencyPage(Uri uri)
    {
        var status = 0;
        string? location = null;
        string? error = null;
        try
        {
            using var request = new HttpRequestMessage(HttpMethod.Get, uri);
            using var response = await NoRedirectHttp.SendAsync(request, HttpCompletionOption.ResponseHeadersRead);
            status = (int)response.StatusCode;
            location = response.Headers.Location?.OriginalString;
        }
        catch (Exception ex)
        {
            error = ex.Message;
        }

        if (FleetUrls.TransparencyRedirectTarget(status, location) is { } target)
        {
            if (NavigationPolicy.CanOpenExternally(target)) LaunchWithShell(target);
            return;
        }

        // The page's links embed the token it was rendered with, so a rejection means it rotated. Recover the same way as a 401/403 inside
        // the WebView: re-read the token and reload the page.
        if (status is 401 or 403)
        {
            NavigationError?.Invoke();
        }
        Debug.WriteLine($"Fleet Desktop: Transparency redirect failed (HTTP {status}): {error ?? "no absolute redirect target"}");
    }

    // ---- External URL handling ----------------------------------------------

    private static void LaunchWithShell(Uri uri)
    {
        try
        {
            // AbsoluteUri keeps the URL percent-encoded, so the shell receives one unambiguous token rather than a string with spaces or
            // unicode in it.
            Process.Start(new ProcessStartInfo
            {
                FileName = uri.AbsoluteUri,
                UseShellExecute = true,
            });
        }
        catch
        {
            // Best-effort; if the OS can't open the URL, we don't bubble up.
        }
    }

    // ---- Theme --------------------------------------------------------------------

    private void ApplyTheme(bool dark)
    {
        var background = dark
            ? new SolidColorBrush(WindowsTheme.DarkWindowBackground)
            : SystemColors.WindowBrush;
        RootGrid.Background = background;
        LoadingOverlay.Background = background;
        ErrorOverlay.Background = background;
        var text = dark ? Brushes.White : SystemColors.WindowTextBrush;
        ErrorTitle.Foreground = text;
        ErrorBody.Foreground = text;
        WindowsTheme.ApplyTitleBar(new WindowInteropHelper(this).Handle, dark);
    }

    // The WebView2 control is a child HWND that WPF can't draw over, so the WebView is hidden while the overlay is up, including during a
    // retry, until a load succeeds.
    private void ShowErrorOverlay()
    {
        _failedNavigationUri = _pendingNavigationUri;
        LoadingOverlay.Visibility = Visibility.Collapsed;
        WebView.Visibility = Visibility.Hidden;
        ErrorRetryButton.IsEnabled = true;
        ErrorRetryButton.Content = "Try again";
        ErrorOverlay.Visibility = Visibility.Visible;
    }

    private void HideErrorOverlay()
    {
        if (ErrorOverlay.Visibility != Visibility.Visible) return;
        ErrorOverlay.Visibility = Visibility.Collapsed;
        WebView.Visibility = Visibility.Visible;
    }

    private void OnErrorRetryClick(object sender, RoutedEventArgs e)
    {
        if (!_coreReady && !_browserExited) return;
        if (_policy.RetryTarget(_failedNavigationUri) is not { } target) return;
        ErrorRetryButton.IsEnabled = false;
        ErrorRetryButton.Content = "Connecting...";
        if (_browserExited)
        {
            RecreateWebView();
            return;
        }
        WebView.CoreWebView2.Navigate(target.AbsoluteUri);
    }

    private void OnUserPreferenceChanged(object sender, UserPreferenceChangedEventArgs e)
    {
        if (e.Category != UserPreferenceCategory.General) return;
        Dispatcher.BeginInvoke(() =>
        {
            ApplyTheme(WindowsTheme.IsDarkMode());
            // DWM keeps the old caption colors on a window that is already drawn until its activation changes; flip the non-client active
            // state to repaint it now.
            var handle = new WindowInteropHelper(this).Handle;
            if (handle == IntPtr.Zero || !IsVisible) return;
            NativeMethods.SendMessageW(handle, NativeMethods.WM_NCACTIVATE, IsActive ? IntPtr.Zero : new IntPtr(1), IntPtr.Zero);
            NativeMethods.SendMessageW(handle, NativeMethods.WM_NCACTIVATE, IsActive ? new IntPtr(1) : IntPtr.Zero, IntPtr.Zero);
        });
    }

    protected override void OnSourceInitialized(EventArgs e)
    {
        base.OnSourceInitialized(e);
        var handle = new WindowInteropHelper(this).Handle;
        WindowsTheme.ApplyTitleBar(handle, WindowsTheme.IsDarkMode());
        HwndSource.FromHwnd(handle)?.AddHook(WndProc);
    }

    private const int WmEndSession = 0x0016;

    private IntPtr WndProc(IntPtr hwnd, int msg, IntPtr wParam, IntPtr lParam, ref bool handled)
    {
        // Sign-out, shutdown, or an update closing the app. Windows can end the process as soon as WM_ENDSESSION returns, before the queued
        // Shutdown runs OnClosing, so save the window placement here.
        if (msg == WmEndSession && wParam != IntPtr.Zero)
        {
            SavePlacement();
            Application.Current.Shutdown(0);
        }
        return IntPtr.Zero;
    }

    // ---- Show/Close hooks ----------------------------------------------------

    protected override void OnClosing(System.ComponentModel.CancelEventArgs e)
    {
        SavePlacement();
        base.OnClosing(e);
    }

    protected override void OnClosed(EventArgs e)
    {
        SystemEvents.UserPreferenceChanged -= OnUserPreferenceChanged;
        base.OnClosed(e);
        // ShutdownMode is OnExplicitShutdown. Ignored if a shutdown is already under way.
        Application.Current.Shutdown(0);
    }

    public new void Show()
    {
        if (Visibility != Visibility.Visible)
        {
            base.Show();
        }
        if (WindowState == WindowState.Minimized) WindowState = WindowState.Normal;
        Activate();
        // Brief Topmost flicker forces the window to the foreground — common WPF pattern for bringing a window forward without leaving it
        // pinned on top.
        Topmost = true;
        Topmost = false;
        Focus();

        WindowShown?.Invoke();
    }

    private static async Task FadeOutAsync(UIElement element, TimeSpan duration)
    {
        var anim = new System.Windows.Media.Animation.DoubleAnimation
        {
            From = 1.0,
            To = 0.0,
            Duration = duration,
        };
        var tcs = new TaskCompletionSource<bool>();
        anim.Completed += (_, _) =>
        {
            element.Visibility = Visibility.Collapsed;
            element.Opacity = 1.0;
            tcs.TrySetResult(true);
        };
        element.BeginAnimation(UIElement.OpacityProperty, anim);
        await tcs.Task;
    }
}
