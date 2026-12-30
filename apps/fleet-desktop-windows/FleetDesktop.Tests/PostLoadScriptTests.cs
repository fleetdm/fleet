using System;
using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public class PostLoadScriptTests
{
    private DateTime _now = new(2026, 1, 1, 0, 0, 0, DateTimeKind.Utc);

    private PostLoadScript NewScript() => new(() => _now);

    [Fact]
    public void RunsOnce()
    {
        var script = NewScript();
        Assert.Null(script.Take());
        script.Queue("click");
        Assert.Equal("click", script.Take());
        Assert.Null(script.Take());
    }

    [Fact]
    public void WaitsThroughASignInThatStartsBeforeItRuns()
    {
        var script = NewScript();
        script.Queue("click");
        script.OnSignInStarted();
        _now += TimeSpan.FromMinutes(5);
        Assert.Equal("click", script.Take());
        Assert.Null(script.Take());
    }

    [Fact]
    public void RunsAgainWhenItsPageLeavesForASignIn()
    {
        var script = NewScript();
        script.Queue("click");
        script.Take();
        _now += TimeSpan.FromSeconds(1);
        script.OnSignInStarted();
        _now += TimeSpan.FromMinutes(5);
        Assert.Equal("click", script.Take());
        Assert.Null(script.Take());
    }

    [Fact]
    public void ALaterSignInDoesNotRunItAgain()
    {
        var script = NewScript();
        script.Queue("click");
        script.Take();
        _now += PostLoadScript.SearchTime + TimeSpan.FromSeconds(1);
        script.OnSignInStarted();
        Assert.Null(script.Take());
    }

    [Fact]
    public void ANewerLinkReplacesTheOneThatRan()
    {
        var script = NewScript();
        script.Queue("update all");
        script.Take();
        script.Queue("install all");
        script.OnSignInStarted();
        Assert.Equal("install all", script.Take());
        Assert.Null(script.Take());
    }
}
