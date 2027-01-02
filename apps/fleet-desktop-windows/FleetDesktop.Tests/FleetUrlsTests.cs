using FleetDesktop;
using Xunit;

namespace FleetDesktop.Tests;

public class FleetUrlsTests
{
    [Theory]
    [InlineData(null, null)]
    [InlineData("   ", null)]
    [InlineData("fleet.example.com", "https://fleet.example.com")]
    [InlineData(" fleet.example.com:8080 ", "https://fleet.example.com:8080")]
    [InlineData("https-fleet.example.com:8443", "https://https-fleet.example.com:8443")]
    [InlineData("HTTP-FLEET.EXAMPLE.COM", "https://HTTP-FLEET.EXAMPLE.COM")]
    [InlineData("https://fleet.example.com", "https://fleet.example.com")]
    [InlineData("HTTPS://fleet.example.com", "HTTPS://fleet.example.com")]
    // Kept as is so config validation rejects it rather than silently upgrading it.
    [InlineData("http://fleet.example.com", "http://fleet.example.com")]
    public void NormalizeFleetUrl(string? value, string? want)
    {
        Assert.Equal(want, FleetUrls.NormalizeFleetUrl(value));
    }

    [Theory]
    [InlineData("abc-DEF_123", true)]
    [InlineData("", false)]
    [InlineData(null, false)]
    [InlineData("abc/def", false)]
    [InlineData("abc def", false)]
    [InlineData("abc%2F", false)]
    [InlineData("../x", false)]
    public void IsValidToken(string? token, bool want)
    {
        Assert.Equal(want, FleetUrls.IsValidToken(token));
    }

    [Theory]
    [InlineData("self-service", true)]
    [InlineData("SOFTWARE", true)]
    [InlineData("policies", true)]
    [InlineData("transparency", false)]
    [InlineData("", false)]
    public void IsValidPage(string page, bool want)
    {
        Assert.Equal(want, FleetUrls.IsValidPage(page));
    }

    [Theory]
    [InlineData("fleet://install_all?category_id=12", "12")]
    [InlineData("fleet://install_all?category_id=12&category_id=13", "12")]
    [InlineData("fleet://install_all?category_id=12abc", null)]
    [InlineData("fleet://install_all?category_id=-1", null)]
    [InlineData("fleet://install_all?category_id=%31%32", "12")]
    [InlineData("fleet://install_all?category_id=1%26x%3D2", null)]
    [InlineData("fleet://install_all?category_id=", null)]
    [InlineData("fleet://install_all", null)]
    public void ExtractCategoryId(string url, string? want)
    {
        Assert.Equal(want, FleetUrls.ExtractCategoryId(new Uri(url)));
    }

    [Fact]
    public void BuildDeviceUrl()
    {
        Assert.Equal("https://fleet.example.com/device/tok/self-service",
            FleetUrls.BuildDeviceUrl("https://fleet.example.com", "tok", "self-service")?.AbsoluteUri);
        Assert.Equal("https://fleet.example.com/device/tok/self-service?category_id=7",
            FleetUrls.BuildDeviceUrl("https://fleet.example.com", "tok", "self-service", "7")?.AbsoluteUri);
        Assert.Null(FleetUrls.BuildDeviceUrl(null, "tok", "self-service"));
        Assert.Null(FleetUrls.BuildDeviceUrl("https://fleet.example.com", "", "self-service"));
    }

    [Fact]
    public void BuildApiUrl()
    {
        Assert.Equal("https://fleet.example.com:8443/api/latest/fleet/device/tok/desktop",
            FleetUrls.BuildApiUrl("https://fleet.example.com:8443", "tok", "desktop")?.AbsoluteUri);
        Assert.Null(FleetUrls.BuildApiUrl("https://fleet.example.com", null, "desktop"));
    }

    [Theory]
    [InlineData("https://fleet.example.com/device/tok/policies", true)]
    [InlineData("HTTPS://FLEET.EXAMPLE.COM/x", true)]
    [InlineData("https://fleet.example.com:443/x", true)]
    [InlineData("http://fleet.example.com/device/tok", false)]
    [InlineData("https://fleet.example.com:8443/device/tok", false)]
    [InlineData("https://other.example.com/device/tok", false)]
    [InlineData("https://fleet.example.com.evil.com/device/tok", false)]
    public void IsFleetOrigin(string uri, bool want)
    {
        Assert.Equal(want, FleetUrls.IsFleetOrigin(new Uri("https://fleet.example.com/device/tok/self-service"), new Uri(uri)));
    }

    [Theory]
    [InlineData("https://fleet.example.com/api/v1/fleet/device/tok/transparency", true)]
    [InlineData("https://fleet.example.com/api/latest/fleet/device/tok/transparency", true)]
    [InlineData("https://fleet.example.com/prefix/api/v1/fleet/device/tok/transparency", true)]
    [InlineData("https://fleet.example.com/api/v1/fleet/device/tok/desktop", false)]
    [InlineData("https://fleet.example.com/device/tok/transparency", false)]
    public void IsTransparencyPath(string uri, bool want)
    {
        Assert.Equal(want, FleetUrls.IsTransparencyPath(new Uri(uri)));
    }

    [Theory]
    [InlineData("https://idp.example.com/app/fleet/sso/saml?SAMLRequest=fZJBb9sw&RelayState=abc", true)]
    [InlineData("https://idp.example.com/sso/saml?RelayState=abc&SAMLRequest=fZJBb9sw", true)]
    [InlineData("https://idp.example.com/sso/saml?SAMLRequest=", false)]
    [InlineData("https://idp.example.com/help", false)]
    [InlineData("https://example.com/?q=SAMLRequest", false)]
    public void IsSamlRequest(string uri, bool want)
    {
        Assert.Equal(want, FleetUrls.IsSamlRequest(new Uri(uri)));
    }

    [Theory]
    [InlineData("https://fleet.example.com", true)]
    [InlineData("HTTPS://fleet.example.com:8443/", true)]
    [InlineData("http://fleet.example.com", false)]
    [InlineData("https://", false)]
    [InlineData("fleet.example.com", false)]
    [InlineData("", false)]
    [InlineData(null, false)]
    public void IsUsableFleetUrl(string? url, bool want)
    {
        Assert.Equal(want, FleetUrls.IsUsableFleetUrl(url));
    }

    [Theory]
    [InlineData(302, "https://example.org/transparency", "https://example.org/transparency")]
    [InlineData(307, "http://example.org/", "http://example.org/")]
    [InlineData(301, "mailto:it@example.com", "mailto:it@example.com")]
    // Relative targets would resolve against the endpoint and keep the device token in the path.
    [InlineData(302, "/transparency", null)]
    [InlineData(302, "transparency", null)]
    [InlineData(302, "", null)]
    [InlineData(302, null, null)]
    [InlineData(200, "https://example.org/", null)]
    [InlineData(401, "https://example.org/", null)]
    public void TransparencyRedirectTarget(int status, string? location, string? want)
    {
        Assert.Equal(want, FleetUrls.TransparencyRedirectTarget(status, location)?.OriginalString);
    }

    [Theory]
    [InlineData("https://fleet.example.com/device/old/policies", "https://fleet.example.com/device/new/policies")]
    [InlineData("https://fleet.example.com/device/old/self-service?category_id=3&page=1",
        "https://fleet.example.com/device/new/self-service?category_id=3&page=1")]
    [InlineData("https://fleet.example.com/device/old", "https://fleet.example.com/device/new")]
    [InlineData("https://fleet.example.com/device/", null)]
    [InlineData("https://fleet.example.com/device/sso-error", null)]
    [InlineData("https://fleet.example.com/device/older/policies", null)]
    [InlineData("https://fleet.example.com/api/v1/fleet/mdm/sso/callback", null)]
    [InlineData("https://fleet.example.com/api/latest/fleet/device/old/transparency", null)]
    [InlineData("http://fleet.example.com/device/old/policies", null)]
    [InlineData("https://fleet.example.com:8443/device/old/policies", null)]
    [InlineData("https://idp.example.com/device/old/policies", null)]
    [InlineData("about:blank", null)]
    public void WithToken(string page, string? want)
    {
        var home = new Uri("https://fleet.example.com/device/old/self-service");
        Assert.Equal(want, FleetUrls.WithToken(home, new Uri(page), "new")?.AbsoluteUri);
        Assert.Equal(want != null, FleetUrls.IsDevicePage(home, new Uri(page)));
    }

    [Theory]
    [InlineData("https://example.com/fleet", "/device/old/policies", "https://example.com/fleet/device/new/policies")]
    [InlineData("https://example.com/device", "/device/old/policies", "https://example.com/device/device/new/policies")]
    [InlineData("https://example.com/device/fleet", "/device/old", "https://example.com/device/fleet/device/new")]
    public void WithTokenKeepsTheServersUrlPrefix(string baseUrl, string page, string want)
    {
        var home = FleetUrls.BuildDeviceUrl(baseUrl, "old", "self-service")!;
        Assert.Equal(want, FleetUrls.WithToken(home, new Uri(baseUrl + page), "new")?.AbsoluteUri);
        Assert.Null(FleetUrls.WithToken(home, new Uri("https://example.com/device/old/policies"), "new"));
    }
}
