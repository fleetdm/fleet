using System;
using System.Collections.Generic;

namespace FleetDesktop;

/// <summary>What the main window does with a navigation or a new-window request.</summary>
internal enum NavigationAction
{
    /// <summary>Let the WebView load it.</summary>
    Allow,

    /// <summary>Cancel it and do nothing else.</summary>
    Block,

    /// <summary>Cancel it and load it in the main WebView (new-window requests only).</summary>
    LoadInView,

    /// <summary>Cancel it and resolve the transparency redirect natively.</summary>
    OpenTransparency,

    /// <summary>Cancel it and open it in the default browser.</summary>
    OpenExternal,

    /// <summary>Cancel it and hand it to a native authenticator app; the SSO flow stays active.</summary>
    LaunchAuthenticator,

    /// <summary>Cancel it and return to the Fleet device page.</summary>
    GoHome,

    /// <summary>Cancel it and show the error page.</summary>
    ShowError,

    /// <summary>Cancel it and load <see cref="NavigationPolicy.SignInPage"/>.</summary>
    ReturnToSignInPage,
}

/// <summary>How a finished main-window navigation is handled.</summary>
internal enum LoadResult
{
    /// <summary>The page loaded.</summary>
    Loaded,

    /// <summary>Our own policy cancelled it, so it isn't a failure.</summary>
    Cancelled,

    /// <summary>401/403 from Fleet: the device token was rejected, so re-read it and retry.</summary>
    TokenRejected,

    /// <summary>Any other failure: show the error overlay and retry.</summary>
    Failed,
}

/// <summary>
/// The main window's navigation policy, kept free of WPF and WebView2 so it can be unit tested. The device token is in every Fleet
/// URL, so this decides where the WebView may go, what opens in the browser, and how an SSO flow is let through.
/// </summary>
internal sealed class NavigationPolicy
{
    /// <summary>How long an SSO flow may run before external navigation is cut off.</summary>
    public static readonly TimeSpan SsoFlowTimeout = TimeSpan.FromMinutes(10);

    /// <summary>URL schemes safe to open in the default browser.</summary>
    private static readonly HashSet<string> AllowedExternalSchemes = new(StringComparer.OrdinalIgnoreCase)
    {
        "https", "http", "mailto",
    };

    /// <summary>
    /// URL schemes of native authenticator apps an IdP launches mid-flow. Okta Verify registers <c>com-okta-authenticator</c>; Okta's
    /// sign-in page navigates to it (from a hidden iframe) for FastPass when its localhost loopback probe fails, then polls Okta for
    /// the app's answer.
    /// </summary>
    private static readonly HashSet<string> AuthenticatorSchemes = new(StringComparer.OrdinalIgnoreCase)
    {
        "com-okta-authenticator",
    };

    private readonly Func<DateTime> _utcNow;
    private DateTime? _ssoFlowStartedAt;

    public NavigationPolicy(Func<DateTime>? utcNow = null)
    {
        _utcNow = utcNow ?? (() => DateTime.UtcNow);
    }

    /// <summary>The Fleet device page the window returns to. Its host and port define the Fleet origin.</summary>
    public Uri? Home { get; set; }

    /// <summary>
    /// Host of the external IdP page an SSO flow is on, or null when there's no flow. It follows the flow from host to host.
    /// </summary>
    public string? SsoHost { get; private set; }

    /// <summary>The page the last sign-in started from. Fleet always returns to the device page's default tab, so without this a link to
    /// Policies, or to a button on Self-service, would lose its page.</summary>
    public Uri? SignInPage { get; private set; }

    /// <summary>Stays true after the flow expires, until the next navigation ends it. See <see cref="SsoFlowFresh"/>.</summary>
    public bool SsoFlowActive => SsoHost != null;

    /// <summary>A flow is in progress and hasn't expired, so the user may still be signing in.</summary>
    public bool SsoFlowFresh => SsoFlowActive && !SsoFlowExpired;

    /// <summary>Flows expire after <see cref="SsoFlowTimeout"/>, so the chromeless WebView can't render external sites
    /// indefinitely.</summary>
    public bool SsoFlowExpired => _ssoFlowStartedAt is { } started && _utcNow() - started > SsoFlowTimeout;

    /// <summary>Ends the SSO flow. Called on navigation errors and when a Fleet page finishes loading after a flow.</summary>
    public void ResetSsoFlow()
    {
        SsoHost = null;
        _ssoFlowStartedAt = null;
    }

    /// <summary>Remembers <paramref name="page"/>, the one on screen when an SSO flow starts. Signing in again from Fleet's sign-in error
    /// page keeps the page of the first try.</summary>
    public void OnSignInStarted(Uri? page)
    {
        if (page != null && !FleetUrls.HasSignInError(page)) SignInPage = page;
    }

    /// <summary>Whether this is Fleet's redirect after a successful sign-in, and to another page than the one it started from.</summary>
    private bool IsReturnToAnotherPage(Uri uri) =>
        SsoFlowActive && SignInPage is { } page && FleetUrls.IsDevicePage(page, uri) && !FleetUrls.HasSignInError(uri) &&
        uri.PathAndQuery != page.PathAndQuery;

    /// <summary>Case-insensitive check against the Fleet server host. Every policy decision goes through this one comparison.</summary>
    public bool IsFleetHost(string? host) =>
        host != null && Home != null && string.Equals(host, Home.Host, StringComparison.OrdinalIgnoreCase);

    /// <summary>HTTPS on the Fleet host and port. A host match alone would let an http:// link carry the device token
    /// unencrypted.</summary>
    public bool IsFleetOrigin(Uri uri) => Home != null && FleetUrls.IsFleetOrigin(Home, uri);

    private bool IsCurrentSsoHost(string? host) =>
        host != null && string.Equals(host, SsoHost, StringComparison.OrdinalIgnoreCase);

    /// <summary>
    /// Fleet's device transparency endpoint, which redirects to the admin-configured transparency page. Loaded in the WebView, that
    /// redirect off the Fleet host would look like the start of an SSO flow and render the external page in-app with no way back.
    /// The request carries the device token, so it must be on the Fleet origin.
    /// </summary>
    public bool IsTransparencyEndpoint(Uri uri) => IsFleetOrigin(uri) && FleetUrls.IsTransparencyPath(uri);

    /// <summary>Whether the default browser may be asked to open this URL.</summary>
    public static bool CanOpenExternally(Uri uri) => AllowedExternalSchemes.Contains(uri.Scheme ?? "");

    private bool IsAuthenticatorLaunch(Uri uri) =>
        SsoFlowFresh && AuthenticatorSchemes.Contains(uri.Scheme ?? "");

    private static NavigationAction External(Uri uri) => CanOpenExternally(uri) ? NavigationAction.OpenExternal : NavigationAction.Block;

    /// <summary>
    /// Decides a top-level navigation. <paramref name="currentHost"/> is the host of the document the WebView is showing.
    /// Starts or ends the SSO flow as a side effect.
    /// </summary>
    public NavigationAction OnNavigationStarting(Uri uri, bool isRedirected, bool isUserInitiated, string? currentHost)
    {
        var scheme = uri.Scheme?.ToLowerInvariant() ?? "";

        if (IsTransparencyEndpoint(uri)) return NavigationAction.OpenTransparency;

        // The device token is in the URL, so cleartext or another port on the Fleet host is refused rather than opened externally.
        // Not navigating home avoids a loop if the server itself redirects to HTTP.
        if (IsFleetHost(uri.Host))
        {
            if (!IsFleetOrigin(uri)) return NavigationAction.Block;
            return isRedirected && IsReturnToAnotherPage(uri) ? NavigationAction.ReturnToSignInPage : NavigationAction.Allow;
        }
        if (scheme == "about") return NavigationAction.Allow;

        // During an SSO flow, the WebView may go to any host, but only over HTTPS and only while the flow is fresh. Sign-ins move between
        // hosts, and WebView2 also reports a submitted form, or a script that runs just after a click, as user-initiated: Entra ID sends a
        // federated user to their company's IdP that way. So a link click can't be told apart, and opens in the WebView too.
        if (SsoFlowActive)
        {
            if (IsAuthenticatorLaunch(uri)) return NavigationAction.LaunchAuthenticator;
            if (scheme != "https" || SsoFlowExpired)
            {
                // Cancelling alone would strand the WebView on the IdP page.
                ResetSsoFlow();
                return NavigationAction.GoHome;
            }
            SsoHost = uri.Host.ToLowerInvariant();
            return NavigationAction.Allow;
        }

        // SSO starts when a Fleet page, with no flow active, is sent to an external HTTPS host by something other than a user's
        // link click. Requiring the current document to be a Fleet page mirrors the macOS sourceFrame check: otherwise a page left
        // behind by an expired flow could restart the flow forever. Fleet's "Sign in again" button sets location.href right after a
        // click, which WebView2 reports as user-initiated, so a SAML request URL also starts the flow.
        if (scheme == "https" && (isRedirected || !isUserInitiated || FleetUrls.IsSamlRequest(uri)) && IsFleetHost(currentHost))
        {
            SsoHost = uri.Host.ToLowerInvariant();
            _ssoFlowStartedAt = _utcNow();
            return NavigationAction.Allow;
        }

        // Something in front of Fleet, such as a login proxy, redirected the first load. Going home would get the same redirect forever.
        if (string.IsNullOrEmpty(currentHost)) return NavigationAction.ShowError;

        // An external link from a Fleet page opens in the browser. A WebView stranded on an external page with no active flow (an
        // expired or abandoned SSO) goes home instead, or every scripted retry there would open another browser tab.
        return IsFleetHost(currentHost) ? External(uri) : NavigationAction.GoHome;
    }

    /// <summary>
    /// Decides a <c>target="_blank"</c> link or <c>window.open</c>. The Fleet origin, and the current SSO host while the flow is
    /// fresh, load in the main view; everything else goes to the browser.
    /// </summary>
    public NavigationAction OnNewWindowRequested(Uri uri)
    {
        if (IsTransparencyEndpoint(uri)) return NavigationAction.OpenTransparency;
        if (IsFleetHost(uri.Host) && !IsFleetOrigin(uri)) return NavigationAction.Block;
        if (IsFleetOrigin(uri) || (SsoFlowFresh && IsCurrentSsoHost(uri.Host))) return NavigationAction.LoadInView;
        if (IsAuthenticatorLaunch(uri)) return NavigationAction.LaunchAuthenticator;
        return External(uri);
    }

    /// <summary>
    /// What the error page's Try again loads: the URL that failed if it's a device page, otherwise <see cref="Home"/>. An SSO callback
    /// accepts only POST, and an IdP page belongs to a flow that has ended, so neither can be loaded again.
    /// </summary>
    public Uri? RetryTarget(string? failedUrl) =>
        Home != null && Uri.TryCreate(failedUrl, UriKind.Absolute, out var failed) && FleetUrls.IsDevicePage(Home, failed) ? failed : Home;

    /// <summary>
    /// Classifies a finished navigation. WebView2 reports 4xx as unsuccessful, so an expired token is checked first; like the macOS
    /// app, the token is re-read and the page retried rather than an error shown. Ends the SSO flow on anything but a cancellation or
    /// an IdP page. <paramref name="isBrowserErrorPage"/> is true when the browser shows its own error page instead of the server's.
    /// </summary>
    public LoadResult OnNavigationCompleted(int? httpStatus, bool isSuccess, bool isCancelled, string? currentHost,
        bool isBrowserErrorPage = false)
    {
        // An IdP's error page is for the user to read, and can be part of the sign-in: some IdPs answer a wrong password with 401 and the
        // form. Without a body there is nothing to read, and the browser's own page has no Try again. A lower status on a failed load means
        // the connection dropped partway, which is a failure on any host.
        if (httpStatus >= 400 && SsoFlowActive && !IsFleetHost(currentHost))
        {
            if (!isBrowserErrorPage) return LoadResult.Loaded;
            ResetSsoFlow();
            return LoadResult.Failed;
        }
        if (httpStatus is 401 or 403)
        {
            ResetSsoFlow();
            return LoadResult.TokenRejected;
        }
        if (!isSuccess)
        {
            if (isCancelled) return LoadResult.Cancelled;
            ResetSsoFlow();
            return LoadResult.Failed;
        }
        // A Fleet page after an SSO flow means the callback completed.
        if (SsoFlowActive && IsFleetHost(currentHost)) ResetSsoFlow();
        return LoadResult.Loaded;
    }
}
