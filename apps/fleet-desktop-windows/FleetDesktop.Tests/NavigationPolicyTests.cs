using System;
using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public class NavigationPolicyTests
{
    private const string FleetHost = "fleet.example.com";
    private const string IdpHost = "idp.example.com";
    private static readonly Uri Home = new("https://fleet.example.com/device/abc123/self-service");

    public enum Flow
    {
        None,
        Fresh,
        Expired,
    }

    /// <summary>A policy pointed at <see cref="Home"/>, with an SSO flow on <see cref="IdpHost"/> in the requested state.</summary>
    private static (NavigationPolicy Policy, Action<TimeSpan> Advance) NewPolicy(Flow flow)
    {
        var now = new DateTime(2026, 12, 1, 12, 0, 0, DateTimeKind.Utc);
        var policy = new NavigationPolicy(() => now) { Home = Home };
        void Advance(TimeSpan by) => now += by;
        if (flow != Flow.None)
        {
            var started = policy.OnNavigationStarting(new Uri($"https://{IdpHost}/login"), isRedirected: true, isUserInitiated: false, FleetHost);
            Assert.Equal(NavigationAction.Allow, started);
            Assert.Equal(IdpHost, policy.SsoHost);
        }
        if (flow == Flow.Expired) Advance(NavigationPolicy.SsoFlowTimeout + TimeSpan.FromSeconds(1));
        return (policy, Advance);
    }

    [Theory]
    // No SSO flow.
    [InlineData("Fleet page", "https://fleet.example.com/device/abc123/policies", false, true, FleetHost, Flow.None, NavigationAction.Allow, null)]
    [InlineData("Fleet host in another case", "https://FLEET.example.com/device/abc123/software",
        false, true, FleetHost, Flow.None, NavigationAction.Allow, null)]
    [InlineData("Fleet host over http", "http://fleet.example.com/device/abc123/policies",
        true, false, FleetHost, Flow.None, NavigationAction.Block, null)]
    [InlineData("Fleet host on another port", "https://fleet.example.com:8443/device/abc123",
        false, true, FleetHost, Flow.None, NavigationAction.Block, null)]
    [InlineData("transparency endpoint", "https://fleet.example.com/api/latest/fleet/device/abc123/transparency", false, true, FleetHost, Flow.None,
        NavigationAction.OpenTransparency, null)]
    [InlineData("transparency endpoint over http", "http://fleet.example.com/api/latest/fleet/device/abc123/transparency", false, true, FleetHost,
        Flow.None, NavigationAction.Block, null)]
    [InlineData("about:blank", "about:blank", false, false, FleetHost, Flow.None, NavigationAction.Allow, null)]
    [InlineData("link click to another site", "https://example.org/docs", false, true, FleetHost, Flow.None, NavigationAction.OpenExternal, null)]
    [InlineData("mailto link", "mailto:it@example.com", false, true, FleetHost, Flow.None, NavigationAction.OpenExternal, null)]
    [InlineData("file link", "file:///C:/Windows/notepad.exe", false, true, FleetHost, Flow.None, NavigationAction.Block, null)]
    [InlineData("server redirect to an IdP starts SSO", "https://idp.example.com/sso",
        true, false, FleetHost, Flow.None, NavigationAction.Allow, IdpHost)]
    [InlineData("scripted navigation to an IdP starts SSO", "https://IDP.example.com/sso", false, false, FleetHost, Flow.None, NavigationAction.Allow,
        IdpHost)]
    [InlineData("Sign in again click with a SAML request starts SSO", "https://idp.example.com/sso?SAMLRequest=abc",
        false, true, FleetHost, Flow.None,
        NavigationAction.Allow, IdpHost)]
    [InlineData("redirect to an IdP over http goes to the browser", "http://idp.example.com/sso", true, false, FleetHost, Flow.None,
        NavigationAction.OpenExternal, null)]
    [InlineData("redirect from a stranded external page goes home", "https://idp.example.com/sso", true, false, IdpHost, Flow.None,
        NavigationAction.GoHome, null)]
    // The host of about:blank, which the WebView is on before its first page, is empty.
    [InlineData("first load redirected to another host", "https://proxy.example.net/login", true, true, "", Flow.None,
        NavigationAction.ShowError, null)]
    [InlineData("external page with no page loaded", "https://example.org/docs", false, true, null, Flow.None, NavigationAction.ShowError, null)]
    // Fresh SSO flow on the IdP host.
    [InlineData("page on the IdP host", "https://idp.example.com/mfa", false, true, IdpHost, Flow.Fresh, NavigationAction.Allow, IdpHost)]
    [InlineData("redirect to a second IdP host moves the flow", "https://login.example.net/auth", true, false, IdpHost, Flow.Fresh,
        NavigationAction.Allow, "login.example.net")]
    [InlineData("auto-submitted form to a second host moves the flow", "https://login.example.net/auth", false, false, IdpHost, Flow.Fresh,
        NavigationAction.Allow, "login.example.net")]
    [InlineData("form or script after a click moves the flow to a second host", "https://adfs.example.net/adfs/ls", false, true, IdpHost,
        Flow.Fresh, NavigationAction.Allow, "adfs.example.net")]
    [InlineData("mailto link during the flow ends it", "mailto:it@example.com", false, true, IdpHost, Flow.Fresh, NavigationAction.GoHome, null)]
    [InlineData("http during the flow ends it", "http://idp.example.com/mfa", true, false, IdpHost, Flow.Fresh, NavigationAction.GoHome, null)]
    [InlineData("Okta Verify launch", "com-okta-authenticator://challenge?id=1", false, false, IdpHost, Flow.Fresh,
        NavigationAction.LaunchAuthenticator, IdpHost)]
    [InlineData("callback to the Fleet origin", "https://fleet.example.com/api/v1/fleet/sso/callback", true, false, IdpHost, Flow.Fresh,
        NavigationAction.Allow, IdpHost)]
    // Expired SSO flow.
    [InlineData("page on the IdP host after the timeout", "https://idp.example.com/mfa", false, true, IdpHost, Flow.Expired, NavigationAction.GoHome,
        null)]
    [InlineData("second host after the timeout", "https://adfs.example.net/adfs/ls", false, true, IdpHost, Flow.Expired, NavigationAction.GoHome,
        null)]
    [InlineData("Okta Verify launch after the timeout", "com-okta-authenticator://challenge?id=1", false, false, IdpHost, Flow.Expired,
        NavigationAction.GoHome, null)]
    public void OnNavigationStarting(string name, string url, bool isRedirected, bool isUserInitiated, string? currentHost, Flow flow,
        object want, string? wantSsoHost)
    {
        var (policy, _) = NewPolicy(flow);
        var got = policy.OnNavigationStarting(new Uri(url), isRedirected, isUserInitiated, currentHost);
        Assert.True(want.Equals(got), $"{name}: want {want}, got {got}");
        Assert.True(wantSsoHost == policy.SsoHost, $"{name}: want SSO host {wantSsoHost ?? "none"}, got {policy.SsoHost ?? "none"}");
    }

    [Theory]
    [InlineData("default tab", "/device/abc123/self-service?category_id=3", "/device/abc123", true, NavigationAction.ReturnToSignInPage)]
    [InlineData("started on the default tab", "/device/abc123", "/device/abc123", true, NavigationAction.Allow)]
    [InlineData("sign-in failed", "/device/abc123/policies", "/device/abc123?sso_error=error", true, NavigationAction.Allow)]
    [InlineData("callback", "/device/abc123/policies", "/api/v1/fleet/mdm/sso/callback", false, NavigationAction.Allow)]
    [InlineData("another token", "/device/abc123/policies", "/device/def456", true, NavigationAction.Allow)]
    [InlineData("fleet:// link during the sign-in", "/device/abc123/policies", "/device/abc123/software", false, NavigationAction.Allow)]
    public void ReturnFromSignIn(string name, string startedFrom, string returnsTo, bool isRedirected, object want)
    {
        var (policy, _) = NewPolicy(Flow.Fresh);
        policy.OnSignInStarted(new Uri(Home, startedFrom));
        var got = policy.OnNavigationStarting(new Uri(Home, returnsTo), isRedirected, isUserInitiated: false, IdpHost);
        Assert.True(want.Equals(got), $"{name}: want {want}, got {got}");
        Assert.Equal(new Uri(Home, startedFrom), policy.SignInPage);
    }

    [Fact]
    public void SigningInAgainAfterAFailureKeepsThePage()
    {
        var (policy, _) = NewPolicy(Flow.Fresh);
        policy.OnSignInStarted(new Uri(Home, "/device/abc123/policies"));
        policy.OnSignInStarted(new Uri(Home, "/device/abc123?sso_error=error"));
        policy.OnSignInStarted(null);
        Assert.Equal(new Uri(Home, "/device/abc123/policies"), policy.SignInPage);
    }

    [Fact]
    public void ARedirectBetweenFleetPagesOutsideASignInIsAllowed()
    {
        var (policy, _) = NewPolicy(Flow.Fresh);
        policy.OnSignInStarted(new Uri(Home, "/device/abc123/policies"));
        policy.ResetSsoFlow();
        Assert.Equal(NavigationAction.Allow,
            policy.OnNavigationStarting(new Uri(Home, "/device/abc123"), isRedirected: true, isUserInitiated: false, FleetHost));
    }

    [Theory]
    [InlineData("Fleet origin", "https://fleet.example.com/device/abc123/policies", Flow.None, NavigationAction.LoadInView)]
    [InlineData("Fleet host over http", "http://fleet.example.com/device/abc123/policies", Flow.None, NavigationAction.Block)]
    [InlineData("transparency endpoint", "https://fleet.example.com/api/v1/fleet/device/abc123/transparency", Flow.None,
        NavigationAction.OpenTransparency)]
    [InlineData("another site", "https://example.org/docs", Flow.None, NavigationAction.OpenExternal)]
    [InlineData("file URL", "file:///C:/Windows/notepad.exe", Flow.None, NavigationAction.Block)]
    [InlineData("Okta Verify with no flow", "com-okta-authenticator://challenge", Flow.None, NavigationAction.Block)]
    [InlineData("IdP host during a fresh flow", "https://idp.example.com/popup", Flow.Fresh, NavigationAction.LoadInView)]
    [InlineData("Okta Verify during a fresh flow", "com-okta-authenticator://challenge", Flow.Fresh, NavigationAction.LaunchAuthenticator)]
    [InlineData("another site during a fresh flow", "https://example.org/docs", Flow.Fresh, NavigationAction.OpenExternal)]
    [InlineData("IdP host after the timeout", "https://idp.example.com/popup", Flow.Expired, NavigationAction.OpenExternal)]
    public void OnNewWindowRequested(string name, string url, Flow flow, object want)
    {
        var (policy, _) = NewPolicy(flow);
        var got = policy.OnNewWindowRequested(new Uri(url));
        Assert.True(want.Equals(got), $"{name}: want {want}, got {got}");
    }

    [Theory]
    [InlineData("401 from Fleet", 401, false, false, FleetHost, LoadResult.TokenRejected, false)]
    [InlineData("403 reported as success", 403, true, false, FleetHost, LoadResult.TokenRejected, false)]
    [InlineData("cancelled by our policy", null, false, true, IdpHost, LoadResult.Cancelled, true)]
    [InlineData("network failure", null, false, false, IdpHost, LoadResult.Failed, false)]
    [InlineData("500", 500, false, false, FleetHost, LoadResult.Failed, false)]
    [InlineData("Fleet page loaded", 200, true, false, FleetHost, LoadResult.Loaded, false)]
    [InlineData("IdP page loaded", 200, true, false, IdpHost, LoadResult.Loaded, true)]
    [InlineData("IdP error page", 400, false, false, IdpHost, LoadResult.Loaded, true)]
    [InlineData("IdP answers a wrong password with 401 and the form", 401, false, false, IdpHost, LoadResult.Loaded, true)]
    [InlineData("IdP answers 403", 403, false, false, IdpHost, LoadResult.Loaded, true)]
    [InlineData("IdP unavailable", 503, false, false, IdpHost, LoadResult.Loaded, true)]
    [InlineData("IdP connection dropped partway", 200, false, false, IdpHost, LoadResult.Failed, false)]
    [InlineData("SSO callback fails", 502, false, false, FleetHost, LoadResult.Failed, false)]
    public void OnNavigationCompleted(string name, int? status, bool isSuccess, bool isCancelled, string currentHost, object want,
        bool wantFlowActive)
    {
        var (policy, _) = NewPolicy(Flow.Fresh);
        var got = policy.OnNavigationCompleted(status, isSuccess, isCancelled, currentHost);
        Assert.True(want.Equals(got), $"{name}: want {want}, got {got}");
        Assert.True(wantFlowActive == policy.SsoFlowActive, $"{name}: want flow active {wantFlowActive}");
    }

    [Fact]
    public void AnIdpErrorOutsideAFlowIsAFailure()
    {
        var (policy, _) = NewPolicy(Flow.None);
        Assert.Equal(LoadResult.Failed, policy.OnNavigationCompleted(500, isSuccess: false, isCancelled: false, IdpHost));
    }

    [Theory]
    [InlineData(401)]
    [InlineData(403)]
    [InlineData(500)]
    public void AnIdpErrorWithoutAPageIsAFailure(int status)
    {
        var (policy, _) = NewPolicy(Flow.Fresh);
        Assert.Equal(LoadResult.Failed,
            policy.OnNavigationCompleted(status, isSuccess: false, isCancelled: false, IdpHost, isBrowserErrorPage: true));
        Assert.False(policy.SsoFlowActive);
    }

    [Fact]
    public void ResubmittingAfterAnIdp401StaysInTheFlow()
    {
        var (policy, _) = NewPolicy(Flow.Fresh);
        policy.OnNavigationCompleted(401, isSuccess: false, isCancelled: false, IdpHost);
        Assert.Equal(NavigationAction.Allow,
            policy.OnNavigationStarting(new Uri($"https://{IdpHost}/login"), isRedirected: false, isUserInitiated: true, IdpHost));
    }

    [Theory]
    [InlineData("device page", "https://fleet.example.com/device/abc123/policies?page=1", "https://fleet.example.com/device/abc123/policies?page=1")]
    [InlineData("SSO callback", "https://fleet.example.com/api/v1/fleet/mdm/sso/callback", "https://fleet.example.com/device/abc123/self-service")]
    [InlineData("IdP page", "https://idp.example.com/login", "https://fleet.example.com/device/abc123/self-service")]
    [InlineData("nothing failed yet", null, "https://fleet.example.com/device/abc123/self-service")]
    public void RetryTarget(string name, string? failedUrl, string want)
    {
        var (policy, _) = NewPolicy(Flow.None);
        var got = policy.RetryTarget(failedUrl)?.AbsoluteUri;
        Assert.True(want == got, $"{name}: want {want}, got {got}");
    }

    [Fact]
    public void SsoFlowExpiresOnlyAfterTheTimeout()
    {
        var (policy, advance) = NewPolicy(Flow.Fresh);
        advance(NavigationPolicy.SsoFlowTimeout);
        Assert.False(policy.SsoFlowExpired);
        Assert.True(policy.SsoFlowFresh);
        advance(TimeSpan.FromSeconds(1));
        Assert.True(policy.SsoFlowExpired);
        Assert.False(policy.SsoFlowFresh);
        // The flow only ends at the next navigation, so an abandoned one stays active.
        Assert.True(policy.SsoFlowActive);
    }

    [Fact]
    public void MovingTheFlowToAnotherHostKeepsItsStartTime()
    {
        var (policy, advance) = NewPolicy(Flow.Fresh);
        advance(TimeSpan.FromMinutes(9));
        policy.OnNavigationStarting(new Uri("https://login.example.net/auth"), isRedirected: true, isUserInitiated: false, IdpHost);
        advance(TimeSpan.FromMinutes(2));
        Assert.True(policy.SsoFlowExpired);
    }

    [Fact]
    public void ResetSsoFlowClearsTheFlow()
    {
        var (policy, _) = NewPolicy(Flow.Fresh);
        policy.ResetSsoFlow();
        Assert.False(policy.SsoFlowActive);
        Assert.False(policy.SsoFlowFresh);
        Assert.False(policy.SsoFlowExpired);
    }

    [Fact]
    public void WithoutHomeNothingIsTheFleetOrigin()
    {
        var policy = new NavigationPolicy();
        Assert.False(policy.IsFleetHost(FleetHost));
        Assert.Null(policy.RetryTarget("https://fleet.example.com/device/abc123"));
        Assert.Equal(NavigationAction.ShowError,
            policy.OnNavigationStarting(new Uri("https://fleet.example.com/device/abc123"), isRedirected: false, isUserInitiated: true, null));
    }

    [Theory]
    [InlineData("https://example.org", true)]
    [InlineData("http://example.org", true)]
    [InlineData("MAILTO:it@example.com", true)]
    [InlineData("file:///C:/Windows/notepad.exe", false)]
    [InlineData("ms-settings:privacy", false)]
    [InlineData("com-okta-authenticator://challenge", false)]
    public void CanOpenExternally(string url, bool want)
    {
        Assert.Equal(want, NavigationPolicy.CanOpenExternally(new Uri(url)));
    }
}
