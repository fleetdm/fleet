using System;
using System.IO;
using System.Net.Http;
using System.Threading;
using System.Threading.Tasks;
using System.Windows;
using System.Windows.Threading;
using Microsoft.Win32;

namespace FleetDesktop;

/// <summary>
/// Core service: resolves config, reads the device token, owns the browser window, polls for token rotation, and updates the taskbar
/// overlay badge.
///
/// Port of FleetService.swift from the macOS app, adapted to WPF idioms. Mutable state is protected by <see cref="_stateLock"/>.
/// </summary>
internal sealed class FleetService : IDisposable
{
    public const string WindowTitle = "Fleet Desktop";

    private static readonly TimeSpan TokenRefreshInterval = TimeSpan.FromSeconds(60);
    private static readonly TimeSpan TokenRetryDelay = TimeSpan.FromSeconds(5);

    private const string OrbitServiceKey = @"SYSTEM\CurrentControlSet\Services\Fleet osquery";

    private static readonly HttpClient Http = new(new SocketsHttpHandler
    {
        PooledConnectionLifetime = TimeSpan.FromMinutes(2),
    })
    {
        Timeout = TimeSpan.FromSeconds(30),
    };

    private readonly object _stateLock = new();
    private readonly string _orbitRoot;
    private readonly string _tokenFile;
    private readonly OrbitServiceConfig _serviceConfig;

    private MainWindow? _browserWindow;
    private DispatcherTimer? _refreshTimer;

    private readonly DeviceToken _token = new();
    private readonly PendingLinks _pending = new();

    // Mutable state — guard with _stateLock.
    private string? _baseUrl;
    private bool _isSettingUp;

    public FleetService()
    {
        // On Windows, orbit's configuration is attached to the "Fleet osquery" service by fleetd's own MSI (see ReadOrbitServiceConfig).
        // There is no fleet_url.txt — that file is written only on darwin from an Apple configuration profile.
        _serviceConfig = ReadOrbitServiceConfig();
        _orbitRoot = OrbitServiceConfig.ResolveRootDir(
            Environment.GetEnvironmentVariable("ORBIT_ROOT_DIR"),
            _serviceConfig.RootDir,
            Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles));
        _tokenFile = Path.Combine(_orbitRoot, "identifier");
    }

    /// <summary>
    /// Reads orbit's configuration from the "Fleet osquery" service registration — the same place orbit itself starts from, so the app
    /// needs no configuration of its own (the Windows counterpart of the macOS app reading fleetd's plists).
    ///
    /// fleetd MSIs built since September 2026 set it in the service's <c>Environment</c> value (<c>ORBIT_FLEET_URL=…</c>,
    /// <c>ORBIT_ROOT_DIR=…</c>). Earlier MSIs passed everything as <c>--fleet-url</c> / <c>--root-dir</c> arguments in <c>ImagePath</c>,
    /// and hosts enrolled with those keep that form across orbit's self-updates, so both are supported.
    /// </summary>
    private static OrbitServiceConfig ReadOrbitServiceConfig()
    {
        const string serviceName = OrbitServiceConfig.ServiceName;
        try
        {
            using var key = Registry.LocalMachine.OpenSubKey(OrbitServiceKey);
            if (key == null)
            {
                return new OrbitServiceConfig(null, null, $"the {serviceName} (not installed)");
            }
            // GetValue with DoNotExpandEnvironmentNames preserves any %VAR% tokens; the ImagePath for fleetd is typically a plain string
            // but be safe.
            return OrbitServiceConfig.Resolve(
                key.GetValue("Environment") as string[],
                key.GetValue("ImagePath", null, RegistryValueOptions.DoNotExpandEnvironmentNames) as string);
        }
        catch
        {
            return new OrbitServiceConfig(null, null, $"the {serviceName} (could not be read)");
        }
    }

    // ---- Public entry points -------------------------------------------------

    /// <summary>
    /// Initial run. Resolves config, then creates and shows the browser window. UI thread only.
    /// </summary>
    public void Run(string? initialUrl)
    {
        // A fleet:// launch goes through the same dispatch as a forwarded URL — one host-matching table for both cold start and running-app
        // delivery. It queues the requested action and kicks setup via ShowWindow.
        if (FleetLink.Parse(initialUrl) != null)
        {
            HandleFleetUrl(initialUrl!);
            return;
        }
        // Anything else is a plain launch.

        // Plain launch — resolve config off the UI thread, then bounce back to create the window.
        bool shouldKick;
        lock (_stateLock)
        {
            shouldKick = !_isSettingUp;
            if (shouldKick) _isSettingUp = true;
        }
        if (shouldKick) Task.Run(Setup);
    }

    /// <summary>Called by App when a forwarded fleet:// URL arrives (named pipe).</summary>
    public void HandleFleetUrl(string urlString)
    {
        if (FleetLink.Parse(urlString) is not { } link) return;

        // The window buffers navigations and queued JS internally until its WebView2 core finishes initializing, so it counts as
        // ready the moment it exists: deep links arriving mid-startup are not dropped.
        var window = _browserWindow;

        // Pick up a rotated token before building the link's URL. Otherwise showing the window would reload the current page with the
        // new token, replacing the link's page. Links that don't navigate leave the token to RefreshTokenIfNeeded.
        var navigates = link.Kind is FleetLinkKind.UpdateAll or FleetLinkKind.InstallAll || link.Page != null;
        if (navigates) UpdateCachedToken();

        switch (link.Kind)
        {
            case FleetLinkKind.Refetch:
                RefreshTokenIfNeeded();
                bool hasConfig;
                lock (_stateLock) { hasConfig = _baseUrl != null; }
                if (hasConfig)
                {
                    _ = PerformRefetchAsync();
                }
                else
                {
                    _pending.Add(link);
                }
                ShowWindow();
                return;

            // Update all and Install all click the self-service page's own button, so the install logic stays defined by Fleet's UI
            // rather than duplicated here. Install all opens Fleet's confirmation modal: the user must confirm before anything
            // installs. Its optional ?category_id= first filters the page to that category, matching Fleet's UI.
            case FleetLinkKind.UpdateAll when window != null:
                TriggerUpdateAll();
                return;
            case FleetLinkKind.InstallAll when window != null:
                TriggerInstallAll(link.CategoryId);
                return;

            case FleetLinkKind.Page when window != null:
                if (link.Page != null && TryBuildDeviceUrl(link.Page, out var target))
                {
                    window.Reload(target!);
                }
                window.Show();
                return;

            default:
                // Setup is either running or done; if done, ShowWindow will re-present.
                _pending.Add(link);
                ShowWindow();
                return;
        }
    }

    /// <summary>Called when the user activates the app via taskbar/etc. with no specific URL.</summary>
    public void ShowWindow()
    {
        if (_browserWindow != null)
        {
            Application.Current.Dispatcher.BeginInvoke(() => _browserWindow.Show());
            return;
        }

        // Setup may still be running — pending state will get consumed when it completes.
        bool shouldKick;
        lock (_stateLock)
        {
            shouldKick = !_isSettingUp;
            if (shouldKick) _isSettingUp = true;
        }
        if (shouldKick)
        {
            Task.Run(Setup);
        }
    }

    /// <summary>Reload the current page (View → Reload, F5, Ctrl+R).</summary>
    public void ReloadCurrentPage()
    {
        _browserWindow?.ReloadCurrent();
    }

    /// <summary>
    /// Navigates to the self-service page and clicks its "Update all" button, reusing the Fleet UI's own filter/install logic. Called when
    /// fleet://update_all arrives after the browser has been set up. UI thread only.
    /// </summary>
    private void TriggerUpdateAll()
    {
        if (_browserWindow == null || !TryBuildDeviceUrl("self-service", out var target)) return;
        _browserWindow.RunOnNextLoad(UpdateAllJs);
        _browserWindow.Reload(target!);
        _browserWindow.Show();
    }

    /// <summary>
    /// Navigates to the self-service page (optionally filtered to a category) and clicks its "Install all" button, which opens Fleet's
    /// confirmation modal for the user to accept. Called when fleet://install_all arrives after the browser has been set up. UI
    /// thread only.
    /// </summary>
    private void TriggerInstallAll(string? categoryId)
    {
        if (_browserWindow == null || !TryBuildDeviceUrl("self-service", categoryId, out var target)) return;
        _browserWindow.RunOnNextLoad(InstallAllJs);
        _browserWindow.Reload(target!);
        _browserWindow.Show();
    }

    /// <summary>
    /// JS injected into the self-service page to click its "Update all" button. Retries for a few seconds because the React UI mounts
    /// asynchronously after the navigation completes. Matching on visible button text keeps the install logic owned by Fleet's UI rather
    /// than duplicated in this app.
    /// </summary>
    private const string UpdateAllJs = """
        (function() {
            var attempts = 0;
            var maxAttempts = 60; // ~30s at 500ms
            function tryClick() {
                var btns = document.querySelectorAll('button');
                for (var i = 0; i < btns.length; i++) {
                    var label = (btns[i].textContent || '').trim();
                    if (label === 'Update all' && !btns[i].disabled) {
                        btns[i].click();
                        return;
                    }
                }
                if (++attempts < maxAttempts) {
                    setTimeout(tryClick, 500);
                }
            }
            tryClick();
        })();
        """;

    /// <summary>
    /// JS injected into the self-service page to click its "Install all" button. The trigger button is labeled "Install all (N)" (count in
    /// parentheses); clicking it opens Fleet's confirmation modal. We intentionally stop there — the user must explicitly confirm in the
    /// modal before anything installs, so the deep link never starts installs without acknowledgment. If the trigger is disabled (nothing
    /// left to install) nothing happens, which is the desired outcome.
    /// </summary>
    private const string InstallAllJs = """
        (function() {
            var attempts = 0;
            var maxAttempts = 60; // ~30s at 500ms
            function tryClick() {
                var btns = document.querySelectorAll('button');
                for (var i = 0; i < btns.length; i++) {
                    var label = (btns[i].textContent || '').trim();
                    // Trigger button: "Install all (N)" — has a count in parentheses. Clicking it opens the confirmation modal; the
                    // user confirms.
                    if (label.indexOf('Install all') === 0 && label.indexOf('(') !== -1 && !btns[i].disabled) {
                        btns[i].click();
                        return;
                    }
                }
                if (++attempts < maxAttempts) {
                    setTimeout(tryClick, 500);
                }
            }
            tryClick();
        })();
        """;

    public void Dispose()
    {
        _refreshTimer?.Stop();
        _refreshTimer = null;
        _browserWindow?.SavePlacement();
    }

    // ---- Setup ---------------------------------------------------------------

    private void Setup()
    {
        // Double-guard re-entry. Checking for the window itself (not core readiness) ensures a second Setup can never construct a second
        // MainWindow while the first one's WebView2 is still initializing.
        lock (_stateLock)
        {
            if (_browserWindow != null)
            {
                _isSettingUp = false;
                return;
            }
            // _isSettingUp may already be true (set by ShowWindow/Run); make sure it's true.
            _isSettingUp = true;
        }

        if (!ResolveConfig())
        {
            lock (_stateLock) { _isSettingUp = false; }
            return;
        }

        // Hop to the UI thread to create the window.
        Application.Current.Dispatcher.BeginInvoke(() =>
        {
            var plan = _pending.Take();
            if (plan.Refetch) _ = PerformRefetchAsync();

            if (!TryBuildDeviceUrl(plan.Page, plan.CategoryId, out var url))
            {
                ShowFatalError("Unable to construct self-service URL. Check Fleet configuration.");
                return;
            }

            var window = new MainWindow();
            _browserWindow = window;
            window.NavigationError += OnNavigationError;
            window.WindowShown += OnWindowShown;
            switch (plan.Script)
            {
                case LaunchScript.UpdateAll:
                    window.RunOnNextLoad(UpdateAllJs);
                    break;
                case LaunchScript.InstallAll:
                    window.RunOnNextLoad(InstallAllJs);
                    break;
            }
            window.Preload(url!);

            StartRefreshTimer();

            // Defer the show decision one dispatcher turn so any pending fleet:// URL forwarded via the named pipe is already in
            // pending state.
            Application.Current.Dispatcher.BeginInvoke(() =>
            {
                window.Show();
                lock (_stateLock) { _isSettingUp = false; }
            }, DispatcherPriority.Background);
        });
    }

    /// <summary>Reads the Fleet URL and device token. Returns true if both are valid.</summary>
    private bool ResolveConfig()
    {
        var fleetUrl = ReadFleetUrl();
        if (string.IsNullOrEmpty(fleetUrl))
        {
            ShowFatalError(
                "Fleet Desktop could not find the Fleet server URL.\n\n" +
                $"Expected to read it from {_serviceConfig.Source}.\n\n" +
                "Ensure the Fleet orbit agent (fleetd) is installed and enrolled on this machine. " +
                "Contact your administrator if the problem persists.");
            return false;
        }

        if (!FleetUrls.IsUsableFleetUrl(fleetUrl))
        {
            ShowFatalError(
                "The configured Fleet URL must be a valid HTTPS URL.\n\n" +
                $"Read: {fleetUrl}\n\n" +
                $"Check {_serviceConfig.Source}.");
            return false;
        }

        var token = DeviceToken.Read(_tokenFile);
        if (token == null)
        {
            ShowFatalError(
                $"Device token not found or could not be read at {_tokenFile}.\n\n" +
                "Ensure the Fleet orbit agent is enrolled and the identifier file exists.");
            return false;
        }

        _token.Update(token);
        lock (_stateLock) { _baseUrl = fleetUrl.TrimEnd('/'); }
        return true;
    }

    // ---- Token refresh / badge polling ---------------------------------------

    private void StartRefreshTimer()
    {
        _refreshTimer?.Stop();
        _refreshTimer = new DispatcherTimer(DispatcherPriority.Background)
        {
            Interval = TokenRefreshInterval,
        };
        _refreshTimer.Tick += (_, _) =>
        {
            RefreshTokenIfNeeded();
            _ = FetchDesktopDataAsync();
        };
        _refreshTimer.Start();

        // Kick off an immediate badge fetch so the first update doesn't wait 60s.
        _ = FetchDesktopDataAsync();
    }

    /// <summary>Reloads the current page when the token rotated. Waits while the user is signing in, since a reload would start the
    /// sign-in over. It must not cache the new token then, or no later check would see a change and the page would keep the old one. Fleet
    /// usually accepts the previous token for up to an hour, and otherwise the next failed load picks up the new one.</summary>
    private void RefreshTokenIfNeeded()
    {
        if (_browserWindow == null || _browserWindow.IsSigningIn) return;
        if (UpdateCachedToken()) _browserWindow.ReloadWithToken(_token.Current!);
    }

    /// <summary>Re-reads the token file; returns true when the token changed.</summary>
    private bool UpdateCachedToken() => _token.Update(DeviceToken.Read(_tokenFile));

    private void OnNavigationError()
    {
        // A retry can come due after the user has moved on to signing in. RefreshTokenIfNeeded picks up the token after that.
        if (_browserWindow?.IsSigningIn == true)
        {
            _token.ResetRetries();
            return;
        }
        switch (_token.OnLoadFailed(DeviceToken.Read(_tokenFile)))
        {
            case TokenRecovery.Reload:
                _browserWindow?.ReloadWithToken(_token.Current!);
                return;
            case TokenRecovery.Retry:
                _ = Task.Run(async () =>
                {
                    await Task.Delay(TokenRetryDelay).ConfigureAwait(false);
                    // Re-enter the handler rather than only reloading on a changed token: an unchanged token triggers no navigation,
                    // so nothing else would schedule the remaining attempts.
                    await Application.Current.Dispatcher.InvokeAsync(OnNavigationError);
                });
                return;
            case TokenRecovery.GiveUp:
                _browserWindow?.OnTokenRecoveryGaveUp();
                return;
        }
    }

    private void OnWindowShown()
    {
        RefreshTokenIfNeeded();
    }

    private async Task PerformRefetchAsync()
    {
        if (!TryBuildApiUrl("refetch", out var url)) return;
        try
        {
            using var req = new HttpRequestMessage(HttpMethod.Post, url);
            using var resp = await Http.SendAsync(req).ConfigureAwait(false);
            if (!resp.IsSuccessStatusCode) return;
        }
        catch
        {
            return;
        }

        // After a refetch succeeds, sample the badge twice so policy changes (e.g. an app install that flips a policy to passing) show
        // up quickly.
        _ = Task.Run(async () =>
        {
            await Task.Delay(TimeSpan.FromSeconds(15)).ConfigureAwait(false);
            await FetchDesktopDataAsync().ConfigureAwait(false);
            await Task.Delay(TimeSpan.FromSeconds(15)).ConfigureAwait(false);
            await FetchDesktopDataAsync().ConfigureAwait(false);
        });
    }

    private async Task FetchDesktopDataAsync()
    {
        if (!TryBuildApiUrl("desktop", out var url)) return;
        try
        {
            using var resp = await Http.GetAsync(url).ConfigureAwait(false);
            // 401/403 is the token-rotation window; the next tick re-reads the token.
            if (!resp.IsSuccessStatusCode) return;
            var json = await resp.Content.ReadAsStringAsync().ConfigureAwait(false);
            if (DesktopSummary.FailingCount(json) is not { } count) return;

            await Application.Current.Dispatcher.InvokeAsync(() =>
            {
                _browserWindow?.SetBadge(count);
            });
        }
        catch
        {
            // Network errors are silent — next tick will retry.
        }
    }

    // ---- URL construction ----------------------------------------------------

    private bool TryBuildDeviceUrl(string page, out Uri? result) =>
        TryBuildDeviceUrl(page, null, out result);

    private bool TryBuildDeviceUrl(string page, string? categoryId, out Uri? result)
    {
        string? baseUrl;
        lock (_stateLock) { baseUrl = _baseUrl; }
        result = FleetUrls.BuildDeviceUrl(baseUrl, _token.Current, page, categoryId);
        return result != null;
    }

    private bool TryBuildApiUrl(string suffix, out Uri? result)
    {
        string? baseUrl;
        lock (_stateLock) { baseUrl = _baseUrl; }
        // The newest token, which isn't cached yet if it rotated during a sign-in. See RefreshTokenIfNeeded.
        result = FleetUrls.BuildApiUrl(baseUrl, DeviceToken.Read(_tokenFile) ?? _token.Current, suffix);
        return result != null;
    }

    // ---- Config / file reading ----------------------------------------------

    /// <summary>
    /// Returns the Fleet server URL from orbit's service registration. Debug builds only: the FLEET_URL env var takes precedence for local
    /// testing. It is compiled out of Release builds because a user-writable environment variable must not be able to redirect the device
    /// token to an attacker-controlled host.
    /// </summary>
    private string? ReadFleetUrl()
    {
#if DEBUG
        var fromEnv = Environment.GetEnvironmentVariable("FLEET_URL");
        if (!string.IsNullOrWhiteSpace(fromEnv)) return FleetUrls.NormalizeFleetUrl(fromEnv);
#endif
        return FleetUrls.NormalizeFleetUrl(_serviceConfig.FleetUrl);
    }

    // ---- Error display -------------------------------------------------------

    private static void ShowFatalError(string message)
    {
        void Work()
        {
            MessageBox.Show(message, WindowTitle, MessageBoxButton.OK, MessageBoxImage.Error);
            Application.Current.Shutdown(1);
        }
        if (Application.Current.Dispatcher.CheckAccess())
        {
            Work();
        }
        else
        {
            Application.Current.Dispatcher.Invoke(Work);
        }
    }
}
