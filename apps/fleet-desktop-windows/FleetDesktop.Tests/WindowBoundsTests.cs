using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public class WindowBoundsTests
{
    private const double Frame = 8;
    private const double MinWidth = 480;
    private const double MinHeight = 360;

    // Left, top, width, height in DIPs. Arrays rather than WindowBounds, which is internal and can't appear in a public test signature.
    public static TheoryData<string, double[], double[], double[]> Cases => new()
    {
        { "fits: unchanged", [410, 141, 1100, 750], [0, 0, 1920, 1032], [410, 141, 1100, 750] },
        { "snapped to the left half: unchanged", [-7, 0, 974, 1039], [0, 0, 1920, 1032], [-7, 0, 974, 1039] },
        { "saved at 100%, restored at 200%", [410, 141, 1100, 750], [0, 0, 960, 516], [-8, 0, 976, 524] },
        { "only too tall: height shrinks, width kept", [100, 300, 1100, 750], [0, 0, 1280, 688], [100, 0, 1100, 696] },
        { "past the bottom right: moved in", [1500, 900, 800, 600], [0, 0, 1920, 1032], [1128, 440, 800, 600] },
        { "second display: stays on it", [3500, 900, 800, 600], [1920, 0, 1920, 1032], [3048, 440, 800, 600] },
        { "above the top: moved down", [200, -300, 800, 600], [0, 0, 1920, 1032], [200, 0, 800, 600] },
        { "work area smaller than the minimum: top-left kept", [50, 50, 600, 400], [0, 0, 400, 300], [-8, 0, 480, 360] },
    };

    [Theory]
    [MemberData(nameof(Cases))]
    public void FitTo(string name, double[] saved, double[] workArea, double[] want)
    {
        var got = Bounds(saved).FitTo(Bounds(workArea), Frame, MinWidth, MinHeight);
        Assert.True(Bounds(want) == got, $"{name}: got {got}");
    }

    private static WindowBounds Bounds(double[] r) => new(r[0], r[1], r[2], r[3]);
}
