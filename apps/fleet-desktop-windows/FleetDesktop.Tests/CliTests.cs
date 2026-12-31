using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public class CliTests
{
    [Fact]
    public void NoArgumentsRunsTheGui()
    {
        Assert.Equal(new Cli.Route.RunGui(null), Cli.RouteArgs(Array.Empty<string>()));
    }

    [Theory]
    [InlineData(new[] { "fleet://self-service" }, "fleet://self-service")]
    [InlineData(new[] { "--hidden", "FLEET://policies", "fleet://software" }, "FLEET://policies")]
    [InlineData(new[] { "/minimized" }, null)]
    [InlineData(new[] { "--unknown-flag", "" }, null)]
    public void GuiArguments(string[] args, string? wantUrl)
    {
        Assert.Equal(new Cli.Route.RunGui(wantUrl), Cli.RouteArgs(args));
    }

    [Theory]
    [InlineData("help")]
    [InlineData("--help")]
    [InlineData("-h")]
    [InlineData("/?")]
    public void Help(string arg)
    {
        var usage = Assert.IsType<Cli.Route.Usage>(Cli.RouteArgs(new[] { arg }));
        Assert.Equal(0, usage.Code);
    }

    [Fact]
    public void UnknownSubcommand()
    {
        var usage = Assert.IsType<Cli.Route.Usage>(Cli.RouteArgs(new[] { "bogus" }));
        Assert.Equal((int)ExitCode.Usage, usage.Code);
    }

    [Fact]
    public void Notify()
    {
        var notify = Assert.IsType<Cli.Route.Notify>(Cli.RouteArgs(new[] { "notify", "--url", "https://fleet.example.com/device/tok/notify" }));
        Assert.Equal("https://fleet.example.com/device/tok/notify", notify.Options.Url.AbsoluteUri);
        Assert.False(notify.Options.IsDetachedChild);

        var child = Assert.IsType<Cli.Route.Notify>(Cli.RouteArgs(new[]
        {
            "notify", "--url", "https://fleet.example.com/x", "--detached-child", "--handshake-handle", "1234",
        }));
        Assert.True(child.Options.IsDetachedChild);
        Assert.Equal("1234", child.Options.HandshakeHandle);
    }

    public static TheoryData<string[]> NotifyUsageErrorCases => new()
    {
        new[] { "notify" },
        new[] { "notify", "--url" },
        new[] { "notify", "--url", "http://fleet.example.com/x" },
        new[] { "notify", "--url", "https://" },
        new[] { "notify", "--url", "not a url" },
        new[] { "notify", "--url", "https://fleet.example.com/x", "--bogus" },
        new[] { "notify", "--url", "https://fleet.example.com/x", "--detached-child" },
        new[] { "notify", "--url", "https://fleet.example.com/x", "--handshake-handle", "0" },
        new[] { "notify", "--url", "https://fleet.example.com/x", "--handshake-handle", "abc" },
    };

    [Theory]
    [MemberData(nameof(NotifyUsageErrorCases))]
    public void NotifyUsageErrors(string[] args)
    {
        var usage = Assert.IsType<Cli.Route.Usage>(Cli.RouteArgs(args));
        Assert.Equal((int)ExitCode.Usage, usage.Code);
    }
}
