using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public class FleetLinkTests
{
    [Theory]
    [InlineData("fleet://refetch", FleetLinkKind.Refetch, null, null)]
    [InlineData("FLEET://REFETCH", FleetLinkKind.Refetch, null, null)]
    [InlineData("fleet://update_all", FleetLinkKind.UpdateAll, null, null)]
    [InlineData("fleet://update-all", FleetLinkKind.UpdateAll, null, null)]
    [InlineData("fleet://install_all", FleetLinkKind.InstallAll, null, null)]
    [InlineData("fleet://install-all?category_id=7", FleetLinkKind.InstallAll, null, "7")]
    [InlineData("fleet://policies", FleetLinkKind.Page, "policies", null)]
    [InlineData("fleet://Software/", FleetLinkKind.Page, "software", null)]
    [InlineData("fleet://transparency", FleetLinkKind.Page, null, null)]
    public void Parse(string url, object kind, string? page, string? categoryId)
    {
        Assert.Equal(new FleetLink((FleetLinkKind)kind, page, categoryId), FleetLink.Parse(url));
    }

    [Theory]
    [InlineData(null)]
    [InlineData("")]
    [InlineData("policies")]
    [InlineData("https://fleet.example.com/device/abc")]
    public void ParseRejectsNonFleetUrls(string? url)
    {
        Assert.Null(FleetLink.Parse(url));
    }

    public static TheoryData<string, string[], object> Plans => new()
    {
        { "plain launch", [], new LaunchPlan("self-service", null, false, LaunchScript.None) },
        { "page", ["fleet://policies"], new LaunchPlan("policies", null, false, LaunchScript.None) },
        { "last page wins", ["fleet://policies", "fleet://software"], new LaunchPlan("software", null, false, LaunchScript.None) },
        { "unknown page", ["fleet://nope"], new LaunchPlan("self-service", null, false, LaunchScript.None) },
        { "refetch keeps the page", ["fleet://policies", "fleet://refetch"], new LaunchPlan("policies", null, true, LaunchScript.None) },
        { "update all forces self-service", ["fleet://policies", "fleet://update_all"],
            new LaunchPlan("self-service", null, false, LaunchScript.UpdateAll) },
        { "install all with a category", ["fleet://install_all?category_id=3"],
            new LaunchPlan("self-service", "3", false, LaunchScript.InstallAll) },
        { "update all wins over install all", ["fleet://install_all?category_id=3", "fleet://update_all"],
            new LaunchPlan("self-service", "3", false, LaunchScript.UpdateAll) },
    };

    [Theory]
    [MemberData(nameof(Plans))]
    public void PendingLinksTake(string name, string[] links, object want)
    {
        var pending = new PendingLinks();
        foreach (var link in links) pending.Add(FleetLink.Parse(link)!);
        var got = pending.Take();
        Assert.True(want.Equals(got), $"{name}: got {got}");
    }

    [Fact]
    public void TakeClearsTheQueue()
    {
        var pending = new PendingLinks();
        pending.Add(FleetLink.Parse("fleet://install_all?category_id=3")!);
        pending.Add(FleetLink.Parse("fleet://refetch")!);
        pending.Take();
        Assert.Equal(new LaunchPlan("self-service", null, false, LaunchScript.None), pending.Take());
    }
}
