using System;
using System.IO;
using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public sealed class DeviceTokenTests : IDisposable
{
    private readonly string _dir = Directory.CreateTempSubdirectory("fleet-desktop-tests-").FullName;

    public void Dispose() => Directory.Delete(_dir, recursive: true);

    [Fact]
    public void UpdateAdoptsOnlyValidChangedTokens()
    {
        var token = new DeviceToken();
        Assert.False(token.Update(null));
        Assert.False(token.Update("not/valid"));
        Assert.Null(token.Current);
        Assert.True(token.Update("first"));
        Assert.False(token.Update("first"));
        Assert.True(token.Update("second"));
        Assert.Equal("second", token.Current);
    }

    [Fact]
    public void OnLoadFailedRetriesThenGivesUpAndStartsOver()
    {
        var token = new DeviceToken();
        token.Update("same");
        for (var i = 0; i < DeviceToken.MaxRetryAttempts; i++)
        {
            Assert.Equal(TokenRecovery.Retry, token.OnLoadFailed("same"));
        }
        Assert.Equal(TokenRecovery.GiveUp, token.OnLoadFailed("same"));
        Assert.Equal(TokenRecovery.Retry, token.OnLoadFailed(null));
    }

    [Fact]
    public void OnLoadFailedReloadsOnARotatedTokenAndResetsTheBudget()
    {
        var token = new DeviceToken();
        token.Update("old");
        token.OnLoadFailed("old");
        token.OnLoadFailed("old");
        Assert.Equal(TokenRecovery.Reload, token.OnLoadFailed("new"));
        Assert.Equal("new", token.Current);
        for (var i = 0; i < DeviceToken.MaxRetryAttempts; i++)
        {
            Assert.Equal(TokenRecovery.Retry, token.OnLoadFailed("new"));
        }
        Assert.Equal(TokenRecovery.GiveUp, token.OnLoadFailed("new"));
    }

    [Fact]
    public void ResetRetriesRestoresTheFullBudget()
    {
        var token = new DeviceToken();
        token.Update("same");
        token.OnLoadFailed("same");
        token.OnLoadFailed("same");
        token.ResetRetries();
        for (var i = 0; i < DeviceToken.MaxRetryAttempts; i++)
        {
            Assert.Equal(TokenRecovery.Retry, token.OnLoadFailed("same"));
        }
        Assert.Equal(TokenRecovery.GiveUp, token.OnLoadFailed("same"));
    }

    [Theory]
    [InlineData("abc-DEF_123", "abc-DEF_123")]
    [InlineData("abc123\r\n", "abc123")]
    [InlineData(" \tabc123 \n", "abc123")]
    [InlineData("", null)]
    [InlineData("abc 123", null)]
    [InlineData("../etc", null)]
    public void Read(string contents, string? want)
    {
        var path = Path.Combine(_dir, "identifier");
        File.WriteAllText(path, contents);
        Assert.Equal(want, DeviceToken.Read(path));
    }

    [Fact]
    public void ReadMissingFile()
    {
        Assert.Null(DeviceToken.Read(Path.Combine(_dir, "missing")));
    }
}
