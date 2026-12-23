using System;
using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public class ToastPolicyTests
{
    private static readonly ToastPolicy Policy = new(new Uri("https://fleet.example.com/device/abc123/notification"));
    private static readonly ToastPolicy PolicyOnPort = new(new Uri("https://fleet.example.com:8443/device/abc123/notification"));

    [Theory]
    [InlineData("https://fleet.example.com/x", true, false)]
    [InlineData("https://FLEET.EXAMPLE.COM:443/x", true, false)]
    [InlineData("http://fleet.example.com/x", false, false)]
    [InlineData("https://fleet.example.com:8443/x", false, true)]
    [InlineData("https://fleet.example.com:9999/x", false, false)]
    [InlineData("https://evil.example.com/x", false, false)]
    public void IsSameOrigin(string url, bool wantDefault, bool wantOnPort)
    {
        Assert.Equal(wantDefault, Policy.IsSameOrigin(new Uri(url)));
        Assert.Equal(wantOnPort, PolicyOnPort.IsSameOrigin(new Uri(url)));
    }

    [Theory]
    [InlineData("https://fleet.example.com/device/abc123/notification", true)]
    [InlineData("https://evil.example.com/", false)]
    [InlineData("about:blank", false)]
    [InlineData("", false)]
    [InlineData(null, false)]
    public void IsTrusted(string? source, bool want)
    {
        Assert.Equal(want, Policy.IsTrusted(source));
    }

    [Theory]
    [InlineData("https://fleet.example.com/next", false, ToastNavigation.Allow)]
    [InlineData("about:blank", false, ToastNavigation.Allow)]
    [InlineData("https://example.org/help", true, ToastNavigation.OpenExternal)]
    [InlineData("http://example.org/help", true, ToastNavigation.OpenExternal)]
    [InlineData("mailto:it@example.com", true, ToastNavigation.OpenExternal)]
    [InlineData("https://example.org/help", false, ToastNavigation.Block)]
    [InlineData("http://fleet.example.com/next", false, ToastNavigation.Block)]
    [InlineData("file:///C:/Windows/notepad.exe", true, ToastNavigation.Block)]
    [InlineData("ms-settings:privacy", true, ToastNavigation.Block)]
    [InlineData("not a url", true, ToastNavigation.Block)]
    public void OnNavigationStarting(string url, bool isUserInitiated, object want)
    {
        Assert.Equal(want, Policy.OnNavigationStarting(url, isUserInitiated));
    }

    [Theory]
    [InlineData("https://example.org/help", true)]
    [InlineData("http://example.org/help", true)]
    [InlineData("mailto:it@example.com", false)]
    [InlineData("javascript:alert(1)", false)]
    [InlineData(null, false)]
    public void NewWindowTarget(string? url, bool wantOpened)
    {
        Assert.Equal(wantOpened, ToastPolicy.NewWindowTarget(url) != null);
    }

    public static TheoryData<string, object?> Messages => new()
    {
        { """{"action":"ready"}""", new ToastMessage.Ready() },
        { """{"action":"primary","payload":{"id":"install"}}""", new ToastMessage.Primary("install") },
        { """{"action":"primary"}""", new ToastMessage.Primary(null) },
        { """{"action":"primary","payload":{"id":7}}""", new ToastMessage.Primary(null) },
        { """{"action":"dismiss","payload":{"reason":"close"}}""", new ToastMessage.Dismiss("close") },
        { """{"action":"error","payload":{"message":"boom"}}""", new ToastMessage.Error("boom") },
        { """{"action":"error"}""", new ToastMessage.Error("The page reported an error.") },
        { """{"action":"resize","payload":{"height":240.5}}""", new ToastMessage.Resize(240.5) },
        { """{"action":"resize","payload":{"height":"240"}}""", null },
        { """{"action":"resize"}""", null },
        { """{"action":"log","payload":{"message":"hi"}}""", new ToastMessage.Log("hi") },
        { """{"action":"launch"}""", new ToastMessage.Unknown("launch") },
        { """{"action":"ready","payload":[1]}""", new ToastMessage.Ready() },
        { """{"action":1}""", null },
        { """{"payload":{}}""", null },
        { """["ready"]""", null },
        { "\"ready\"", null },
        { "not json", null },
        { "", null },
    };

    [Theory]
    [MemberData(nameof(Messages))]
    public void ParseMessage(string json, object? want)
    {
        Assert.Equal(want, ToastPolicy.ParseMessage(json));
    }

    public static TheoryData<string, bool, bool, int?, object> Loads => new()
    {
        { "cancelled by our policy", false, true, null, new ToastLoad.Ignore() },
        { "401 reported as a failure", false, false, 401, new ToastLoad.Fail(new ToastOutcome.HttpError(401)) },
        { "404 reported as success", true, false, 404, new ToastLoad.Fail(new ToastOutcome.HttpError(404)) },
        { "network failure", false, false, null, new ToastLoad.Fail(new ToastOutcome.LoadFailed("HostNameNotResolved")) },
        { "redirect status on a failure", false, false, 302, new ToastLoad.Fail(new ToastOutcome.LoadFailed("HostNameNotResolved")) },
        { "200", true, false, 200, new ToastLoad.Probe() },
        { "no status reported", true, false, null, new ToastLoad.Probe() },
    };

    [Theory]
    [MemberData(nameof(Loads))]
    public void OnNavigationCompleted(string name, bool isSuccess, bool isCancelled, int? status, object want)
    {
        var got = ToastPolicy.OnNavigationCompleted(isSuccess, isCancelled, status, "HostNameNotResolved");
        Assert.True(want.Equals(got), $"{name}: got {got}");
    }

    [Theory]
    [InlineData("\"ok\"", null)]
    [InlineData("", null)]
    [InlineData("\"empty\"", typeof(ToastOutcome.LoadFailed))]
    [InlineData("\"error\"", typeof(ToastOutcome.ContentError))]
    public void FromProbe(string probe, Type? want)
    {
        Assert.Equal(want, ToastPolicy.FromProbe(probe)?.GetType());
    }

    [Theory]
    [InlineData(318, 1040, 318)]
    [InlineData(120, 1040, 200)] // raised to the minimum
    [InlineData(2000, 1040, 1006)] // 1040 less two 16 margins and the 2 of border
    [InlineData(1006, 1040, 1006)]
    [InlineData(318, 150, 200)] // a screen too short for the minimum still gets it
    public void ClampPageHeight(double requested, double workAreaHeight, double want)
    {
        Assert.Equal(want, ToastPolicy.ClampPageHeight(requested, workAreaHeight, margin: 16, border: 2, minHeight: 200));
    }

    public static TheoryData<object, object, bool> Outcomes => new()
    {
        { new ToastOutcome.PrimaryAction("install"), ExitCode.Displayed, true },
        { new ToastOutcome.Dismissed(null), ExitCode.Displayed, true },
        { new ToastOutcome.TimedOut(), ExitCode.Displayed, true },
        { new ToastOutcome.LoadFailed("x"), ExitCode.LoadFailed, false },
        { new ToastOutcome.HttpError(401), ExitCode.HttpError, false },
        // An expired token renders a 200 with error copy; the server treats it like the HTTP error it stands for.
        { new ToastOutcome.ContentError("x"), ExitCode.HttpError, false },
        { new ToastOutcome.NoDisplay(), ExitCode.NoDisplay, false },
    };

    [Theory]
    [MemberData(nameof(Outcomes))]
    public void OutcomeResult(object outcome, object wantCode, bool wantShown)
    {
        var (code, message, wasShown) = ((ToastOutcome)outcome).Result;
        Assert.Equal(wantCode, code);
        Assert.Equal(wantShown, wasShown);
        Assert.False(string.IsNullOrEmpty(message));
    }

    [Fact]
    public void OutcomeMessages()
    {
        Assert.Equal("primary action id=install", new ToastOutcome.PrimaryAction("install").Result.Message);
        Assert.Equal("dismissed reason=close", new ToastOutcome.Dismissed("close").Result.Message);
        Assert.Equal("Page returned HTTP 401.", new ToastOutcome.HttpError(401).Result.Message);
        Assert.Equal("Page did not load: Timeout", new ToastOutcome.LoadFailed("Timeout").Result.Message);
    }
}
