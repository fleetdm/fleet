using System;
using System.IO;
using System.IO.Pipes;
using System.Text;
using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public class HandshakeTests
{
    private static readonly TimeSpan Timeout = TimeSpan.FromSeconds(5);

    [Theory]
    [InlineData(ExitCode.Displayed, "ok", "0 ok\n")]
    [InlineData(ExitCode.HttpError, "line one\r\nline two", "31 line one  line two\n")]
    [InlineData(ExitCode.InternalError, "", "70 \n")]
    public void Encode(object code, string message, string want)
    {
        Assert.Equal(want, Handshake.Encode((ExitCode)code, message));
    }

    [Theory]
    [InlineData("0 ok", ExitCode.Displayed, "ok")]
    [InlineData("31 Page returned HTTP 401.", ExitCode.HttpError, "Page returned HTTP 401.")]
    [InlineData("42", ExitCode.NoDisplay, "")]
    public void Decode(string line, object wantCode, string wantMessage)
    {
        Assert.Equal(((ExitCode)wantCode, wantMessage), Handshake.Decode(line));
    }

    [Theory]
    [InlineData("")]
    [InlineData("ok")]
    [InlineData("1 not a known code")]
    [InlineData(" 0 leading space")]
    [InlineData("-1 negative")]
    public void DecodeRejects(string line)
    {
        Assert.Null(Handshake.Decode(line));
    }

    [Fact]
    public void EncodeRoundTrips()
    {
        var line = Handshake.Encode(ExitCode.LoadFailed, "Page did not load: Timeout\nforged 0 ok");
        Assert.Equal((ExitCode.LoadFailed, "Page did not load: Timeout forged 0 ok"), Handshake.Decode(line.TrimEnd('\n')));
    }

    [Theory]
    [InlineData("0 ok\n", "0 ok")]
    [InlineData("0 ok\nextra", "0 ok")]
    [InlineData("31 h\u00e9llo\n", "31 h\u00e9llo")]
    // EOF before the newline: a truncated "31 ..." could otherwise decode as something else.
    [InlineData("0 ok", null)]
    [InlineData("", null)]
    [InlineData("\n", null)]
    public void ReadLine(string sent, string? want)
    {
        using var stream = new MemoryStream(Encoding.UTF8.GetBytes(sent));
        Assert.Equal(want, Handshake.ReadLine(stream, Timeout));
    }

    [Fact]
    public void ReadLineAcceptsTheLongestLine()
    {
        var line = new string('a', Handshake.MaxLength);
        using var stream = new MemoryStream(Encoding.UTF8.GetBytes(line + "\n"));
        Assert.Equal(line, Handshake.ReadLine(stream, Timeout));
    }

    [Fact]
    public void ReadLineRejectsAnOverLongLine()
    {
        using var stream = new MemoryStream(Encoding.UTF8.GetBytes(new string('a', Handshake.MaxLength + 1) + "\n"));
        Assert.Null(Handshake.ReadLine(stream, Timeout));
    }

    [Fact]
    public void ReadLineGivesUpOnASilentWriter()
    {
        // The writer stays open and never sends, like a child whose UI thread is wedged.
        using var server = new AnonymousPipeServerStream(PipeDirection.In);
        using var client = new AnonymousPipeClientStream(PipeDirection.Out, server.ClientSafePipeHandle);
        Assert.Null(Handshake.ReadLine(server, TimeSpan.FromMilliseconds(200)));
    }
}
