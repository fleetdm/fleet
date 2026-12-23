using System.Collections.Generic;
using System.IO;
using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public class DownloadPathTests
{
    private const string Downloads = "downloads";

    [Theory]
    [InlineData(@"C:\Users\jane\Downloads\report.pdf", new string[0], "report.pdf")]
    [InlineData("/tmp/report.pdf", new string[0], "report.pdf")]
    // A server-supplied name can't climb out of the downloads folder.
    [InlineData(@"C:\Users\jane\Downloads\..\..\Startup\evil.exe", new string[0], "evil.exe")]
    [InlineData(@"..\..\evil.exe", new string[0], "evil.exe")]
    [InlineData("C:evil.exe", new string[0], "evil.exe")]
    [InlineData(null, new string[0], "download")]
    [InlineData("", new string[0], "download")]
    [InlineData(@"C:\Users\jane\Downloads\", new string[0], "download")]
    [InlineData(@"C:\Users\jane\..", new string[0], "download")]
    [InlineData("report.pdf", new[] { "report.pdf" }, "report (1).pdf")]
    [InlineData("report.pdf", new[] { "report.pdf", "report (1).pdf", "report (2).pdf" }, "report (3).pdf")]
    [InlineData("README", new[] { "README" }, "README (1)")]
    public void Choose(string? suggested, string[] existing, string want)
    {
        var taken = new HashSet<string>(existing);
        var got = DownloadPath.Choose(Downloads, suggested, path => taken.Contains(Path.GetFileName(path)));
        Assert.Equal(Path.Combine(Downloads, want), got);
    }

    [Fact]
    public void ChooseStopsCountingAtTheCap()
    {
        var got = DownloadPath.Choose(Downloads, "report.pdf", _ => true);
        Assert.Equal(Path.Combine(Downloads, "report (999).pdf"), got);
    }
}
