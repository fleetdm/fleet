using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public class OrbitServiceConfigTests
{
    private const string ImagePath =
        "\"C:\\Program Files\\Orbit\\bin\\orbit\\orbit.exe\" --root-dir \"C:\\Program Files\\Orbit\\.\" --fleet-url https://image.example.com";

    public static TheoryData<string, string[]?, string?, string?, string?, string> Cases => new()
    {
        {
            "environment has both values",
            new[] { "ORBIT_FLEET_URL=https://env.example.com", "ORBIT_ROOT_DIR=D:\\Orbit" },
            ImagePath, "https://env.example.com", "D:\\Orbit", "Environment"
        },
        {
            "environment names are case-insensitive and trimmed",
            new[] { " orbit_fleet_url = https://env.example.com ", "Orbit_Root_Dir=D:\\Orbit" },
            null, "https://env.example.com", "D:\\Orbit", "Environment"
        },
        {
            "only root dir in environment takes the url from ImagePath",
            new[] { "ORBIT_ROOT_DIR=D:\\Orbit" },
            ImagePath, "https://image.example.com", "D:\\Orbit", "ImagePath"
        },
        {
            "only url in environment takes the root dir from ImagePath",
            new[] { "ORBIT_FLEET_URL=https://env.example.com" },
            ImagePath, "https://env.example.com", "C:\\Program Files\\Orbit\\.", "Environment"
        },
        {
            "blank environment values fall back to ImagePath",
            new[] { "ORBIT_FLEET_URL=  ", "ORBIT_ROOT_DIR=" },
            ImagePath, "https://image.example.com", "C:\\Program Files\\Orbit\\.", "ImagePath"
        },
        {
            "no environment uses ImagePath",
            null, ImagePath, "https://image.example.com", "C:\\Program Files\\Orbit\\.", "ImagePath"
        },
        {
            "only url in environment and no ImagePath",
            new[] { "ORBIT_FLEET_URL=https://env.example.com" },
            null, "https://env.example.com", null, "Environment"
        },
        {
            "nothing configured",
            new[] { "OTHER=1", "=bad", "noequals" },
            null, null, null, "no configuration found"
        },
    };

    [Theory]
    [MemberData(nameof(Cases))]
    public void Resolve(string name, string[]? environment, string? imagePath, string? wantUrl, string? wantRoot, string wantSource)
    {
        var config = OrbitServiceConfig.Resolve(environment, imagePath);
        Assert.True(wantUrl == config.FleetUrl, $"{name}: url {config.FleetUrl}");
        Assert.True(wantRoot == config.RootDir, $"{name}: root {config.RootDir}");
        Assert.True(config.Source.Contains(wantSource), $"{name}: source {config.Source}");
    }

    [Theory]
    [InlineData("--fleet-url https://a.example.com --x", "https://a.example.com")]
    [InlineData("--fleet-url=https://a.example.com", "https://a.example.com")]
    [InlineData("--fleet-url \"https://a.example.com/with space\"", "https://a.example.com/with space")]
    [InlineData("--other https://a.example.com", null)]
    public void ExtractArg(string commandLine, string? want)
    {
        Assert.Equal(want, OrbitServiceConfig.ExtractArg(commandLine, "fleet-url"));
    }

    [Theory]
    [InlineData(@"D:\Orbit ", @"C:\Program Files\Orbit\.", @"C:\Program Files", @"D:\Orbit")]
    [InlineData(" ", @"C:\Program Files\Orbit\.", @"C:\Program Files", @"C:\Program Files\Orbit")]
    [InlineData(null, @"E:\Fleet\Orbit\", @"C:\Program Files", @"E:\Fleet\Orbit")]
    [InlineData(null, @"D:\", @"C:\Program Files", @"D:\")]
    [InlineData(null, @"D:\.", @"C:\Program Files", @"D:\")]
    [InlineData(null, @"D:\Orbit\..", @"C:\Program Files", @"D:\Orbit\..")]
    [InlineData(null, @"D:\Orbit\\", @"C:\Program Files", @"D:\Orbit")]
    [InlineData(null, " ", @"C:\Program Files", @"C:\Program Files\Orbit")]
    [InlineData(null, null, "", @"C:\Program Files\Orbit")]
    public void ResolveRootDir(string? fromEnvironment, string? fromService, string programFiles, string want)
    {
        // Path.Combine uses '/' when the tests run on Linux.
        var got = OrbitServiceConfig.ResolveRootDir(fromEnvironment, fromService, programFiles);
        Assert.Equal(want.Replace('\\', '/'), got.Replace('\\', '/'));
    }
}
