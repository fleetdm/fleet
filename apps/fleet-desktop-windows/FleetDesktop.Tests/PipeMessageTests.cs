using System.IO;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public class PipeMessageTests
{
    [Theory]
    [InlineData("fleet://policies", "fleet://policies")]
    [InlineData("  reopen\r\n", "reopen")]
    [InlineData("", null)]
    [InlineData(" \n ", null)]
    public async Task ReadAsync(string sent, string? want)
    {
        using var stream = new MemoryStream(Encoding.UTF8.GetBytes(sent));
        Assert.Equal(want, await PipeMessage.ReadAsync(stream, CancellationToken.None));
    }

    [Fact]
    public async Task ReadAsyncAcceptsTheLongestMessage()
    {
        var message = new string('a', PipeMessage.MaxBytes);
        using var stream = new MemoryStream(Encoding.UTF8.GetBytes(message));
        Assert.Equal(message, await PipeMessage.ReadAsync(stream, CancellationToken.None));
    }

    [Fact]
    public async Task ReadAsyncRejectsAnOverLongMessage()
    {
        using var stream = new MemoryStream(Encoding.UTF8.GetBytes(new string('a', PipeMessage.MaxBytes + 1)));
        Assert.Null(await PipeMessage.ReadAsync(stream, CancellationToken.None));
    }

    [Theory]
    [InlineData("FleetDesktop", "S-1-5-21-1-2-3-1001", 2, "FleetDesktop.S-1-5-21-1-2-3-1001.s2.pipe")]
    [InlineData("FleetDesktop", null, 0, "FleetDesktop.default.s0.pipe")]
    public void PipeName(string name, string? sid, int sessionId, string want)
    {
        Assert.Equal(want, PipeMessage.PipeName(name, sid, sessionId));
    }
}
