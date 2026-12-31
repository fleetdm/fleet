using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public class DesktopSummaryTests
{
    [Theory]
    [InlineData("""{"failing_policies_count": 5, "failing_unhidden_policies_count": 2}""", 2)]
    [InlineData("""{"failing_policies_count": 5, "failing_unhidden_policies_count": 0}""", 0)]
    // Servers older than hidden policies send only the total.
    [InlineData("""{"failing_policies_count": 5}""", 5)]
    [InlineData("""{"failing_policies_count": 5, "failing_unhidden_policies_count": null}""", 5)]
    [InlineData("""{}""", 0)]
    [InlineData("""null""", null)]
    [InlineData("""not json""", null)]
    [InlineData("""{"failing_policies_count": "5"}""", null)]
    public void FailingCount(string json, int? want)
    {
        Assert.Equal(want, DesktopSummary.FailingCount(json));
    }
}
