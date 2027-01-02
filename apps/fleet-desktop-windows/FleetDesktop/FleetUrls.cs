using System;
using System.Collections.Generic;
using System.Linq;
using System.Text.RegularExpressions;
using System.Web;

namespace FleetDesktop;

/// <summary>
/// Fleet URL and device-token rules. Kept free of WPF and registry access so they can be unit tested.
/// </summary>
internal static class FleetUrls
{
    /// <summary>Pages accessible via fleet:// URLs.</summary>
    private static readonly HashSet<string> ValidPages =
        new(StringComparer.OrdinalIgnoreCase) { "self-service", "policies", "software" };

    /// <summary>
    /// Allowed device-token shape: ASCII alphanumerics plus - and _. Rejecting anything else keeps path separators and other URL
    /// metacharacters out of the device URLs built from the token.
    /// </summary>
    private static readonly Regex TokenPattern = new("^[A-Za-z0-9_-]+$", RegexOptions.Compiled);

    internal static bool IsValidPage(string page) => ValidPages.Contains(page);

    internal static bool IsValidToken(string? token) => token != null && TokenPattern.IsMatch(token);

    /// <summary>Trims the value and, like orbit, treats a scheme-less value such as <c>fleet.example.com:8080</c> as HTTPS.</summary>
    internal static string? NormalizeFleetUrl(string? value)
    {
        if (string.IsNullOrWhiteSpace(value)) return null;
        var trimmed = value.Trim();
        return trimmed.Contains("://", StringComparison.Ordinal) ? trimmed : "https://" + trimmed;
    }

    /// <summary>
    /// Extracts and validates the category_id query parameter from a fleet:// URL. Returns the numeric string when present and well-formed,
    /// otherwise null. First value wins, matching the macOS implementation. Validation keeps anything unexpected out of the URL we build
    /// (the Fleet UI parses category_id as an integer).
    /// </summary>
    internal static string? ExtractCategoryId(Uri url)
    {
        var value = HttpUtility.ParseQueryString(url.Query).GetValues("category_id")?.FirstOrDefault();
        return !string.IsNullOrEmpty(value) && value.All(char.IsAsciiDigit) ? value : null;
    }

    internal static Uri? BuildDeviceUrl(string? baseUrl, string? token, string page, string? categoryId = null)
    {
        if (string.IsNullOrEmpty(baseUrl) || string.IsNullOrEmpty(token)) return null;
        var url = $"{baseUrl}/device/{Uri.EscapeDataString(token)}/{Uri.EscapeDataString(page)}";
        if (!string.IsNullOrEmpty(categoryId))
        {
            // Validated as numeric upstream; encoded anyway for defense in depth.
            url += $"?category_id={Uri.EscapeDataString(categoryId)}";
        }
        return Uri.TryCreate(url, UriKind.Absolute, out var result) ? result : null;
    }

    /// <summary>Whether <paramref name="page"/> is one of this device's pages. <paramref name="home"/> is the device page the app loaded
    /// last, so it has the token in use.</summary>
    internal static bool IsDevicePage(Uri home, Uri page) =>
        IsFleetOrigin(home, page) && DeviceRoot(home) is { } root &&
        (page.AbsolutePath == root || page.AbsolutePath.StartsWith(root + "/", StringComparison.Ordinal));

    /// <summary>The same device page with another token, keeping the rest of the path and the query. Null when
    /// <paramref name="page"/> isn't a device page.</summary>
    internal static Uri? WithToken(Uri home, Uri page, string token)
    {
        if (!IsDevicePage(home, page) || DeviceRoot(home) is not { } root) return null;
        var beforeToken = root[..(root.LastIndexOf('/') + 1)];
        return new Uri(home, beforeToken + Uri.EscapeDataString(token) + page.AbsolutePath[root.Length..] + page.Query);
    }

    /// <summary>The path up to and including the token. Takes the last <c>/device/</c>, since the server's URL prefix can contain one
    /// too.</summary>
    private static string? DeviceRoot(Uri home)
    {
        const string marker = "/device/";
        var path = home.AbsolutePath;
        var start = path.LastIndexOf(marker, StringComparison.Ordinal);
        if (start < 0) return null;
        var tokenEnd = path.IndexOf('/', start + marker.Length);
        return tokenEnd < 0 ? path : path[..tokenEnd];
    }

    internal static Uri? BuildApiUrl(string? baseUrl, string? token, string suffix)
    {
        if (string.IsNullOrEmpty(baseUrl) || string.IsNullOrEmpty(token)) return null;
        var url = $"{baseUrl}/api/latest/fleet/device/{Uri.EscapeDataString(token)}/{suffix}";
        return Uri.TryCreate(url, UriKind.Absolute, out var result) ? result : null;
    }

    /// <summary>Whether <paramref name="uri"/> is on the Fleet origin: HTTPS, same host and port as <paramref name="home"/>. A host match
    /// alone would let an http:// link carry the device token unencrypted.</summary>
    internal static bool IsFleetOrigin(Uri home, Uri uri) =>
        string.Equals(uri.Scheme, "https", StringComparison.OrdinalIgnoreCase) &&
        string.Equals(uri.Host, home.Host, StringComparison.OrdinalIgnoreCase) &&
        uri.Port == home.Port;

    /// <summary>Whether the URL carries a SAML redirect-binding request, the shape of the IdP URL Fleet's device SSO sends the page
    /// to.</summary>
    internal static bool IsSamlRequest(Uri uri) =>
        !string.IsNullOrEmpty(HttpUtility.ParseQueryString(uri.Query).Get("SAMLRequest"));

    /// <summary>Whether Fleet sent the user back here because the sign-in failed. The page explains it and offers another try.</summary>
    internal static bool HasSignInError(Uri uri) =>
        !string.IsNullOrEmpty(HttpUtility.ParseQueryString(uri.Query).Get("sso_error"));

    /// <summary>Whether the path ends in Fleet's <c>/api/&lt;version&gt;/fleet/device/&lt;token&gt;/transparency</c>
    /// endpoint. Origin is checked separately.</summary>
    internal static bool IsTransparencyPath(Uri uri)
    {
        var parts = uri.AbsolutePath.Split('/', StringSplitOptions.RemoveEmptyEntries);
        if (parts.Length < 6) return false;
        var tail = parts[^6..];
        return tail[0] == "api" && tail[2] == "fleet" && tail[3] == "device" && tail[5] == "transparency";
    }

    /// <summary>
    /// Whether a Fleet URL is usable: absolute HTTPS with a host. The device token is sent to it, so http:// is refused. A host is
    /// required because Uri accepts values like "https://", which would build a device URL whose host is the path segment "device".
    /// </summary>
    internal static bool IsUsableFleetUrl(string? fleetUrl) =>
        Uri.TryCreate(fleetUrl, UriKind.Absolute, out var parsed) &&
        string.Equals(parsed.Scheme, "https", StringComparison.OrdinalIgnoreCase) &&
        !string.IsNullOrEmpty(parsed.Host);

    /// <summary>
    /// Where the transparency endpoint's response points, or null. Only an absolute redirect target counts: the server sends an
    /// admin's relative transparency URL verbatim, and resolving it against the endpoint would keep the device token in the path.
    /// File URIs are rejected too, since .NET on Linux parses "/path" as one.
    /// </summary>
    internal static Uri? TransparencyRedirectTarget(int status, string? location) =>
        status is >= 300 and <= 399 && Uri.TryCreate(location, UriKind.Absolute, out var target) && !target.IsFile
            ? target
            : null;
}
