using System;
using System.Text.Json;

namespace FleetDesktop;

/// <summary>What the toast does with a navigation.</summary>
internal enum ToastNavigation
{
    Allow,
    OpenExternal,
    Block,
}

/// <summary>A message the notification page posts through the WebView2 bridge.</summary>
internal abstract record ToastMessage
{
    public sealed record Ready : ToastMessage;

    public sealed record Primary(string? Id) : ToastMessage;

    public sealed record Dismiss(string? Reason) : ToastMessage;

    public sealed record Error(string Message) : ToastMessage;

    public sealed record Resize(double Height) : ToastMessage;

    public sealed record Log(string? Message) : ToastMessage;

    public sealed record Unknown(string Action) : ToastMessage;
}

/// <summary>What happens after the toast's page finishes navigating.</summary>
internal abstract record ToastLoad
{
    /// <summary>Our own policy cancelled it, so it isn't a failure: keep waiting.</summary>
    public sealed record Ignore : ToastLoad;

    /// <summary>Nothing will be shown: finish with this outcome.</summary>
    public sealed record Fail(ToastOutcome Outcome) : ToastLoad;

    /// <summary>The page loaded: check it has content before showing it.</summary>
    public sealed record Probe : ToastLoad;
}

/// <summary>
/// The toast's rules, kept free of WPF and WebView2 so they can be unit tested. A chromeless window with no address bar must never
/// end up somewhere the user can't identify, so the toast is confined to the origin it was opened with.
/// </summary>
internal sealed class ToastPolicy
{
    private const int DefaultHttpsPort = 443;

    private readonly string _expectedHost;
    private readonly int _expectedPort;

    public ToastPolicy(Uri url)
    {
        // Without the port, a Fleet server on :8080 would also trust :9999 on that host.
        _expectedHost = url.Host.ToLowerInvariant();
        _expectedPort = url.IsDefaultPort ? DefaultHttpsPort : url.Port;
    }

    public bool IsSameOrigin(Uri candidate) =>
        string.Equals(candidate.Scheme, "https", StringComparison.OrdinalIgnoreCase) &&
        string.Equals(candidate.Host, _expectedHost, StringComparison.OrdinalIgnoreCase) &&
        (candidate.IsDefaultPort ? DefaultHttpsPort : candidate.Port) == _expectedPort;

    /// <summary>Whether a bridge message came from a document on the toast's origin.</summary>
    public bool IsTrusted(string? source) => Uri.TryCreate(source, UriKind.Absolute, out var uri) && IsSameOrigin(uri);

    /// <summary>Same-origin and about:blank load; a user's link click opens in the browser; anything else is refused.</summary>
    public ToastNavigation OnNavigationStarting(string? rawUri, bool isUserInitiated)
    {
        if (!Uri.TryCreate(rawUri, UriKind.Absolute, out var uri)) return ToastNavigation.Block;
        if (IsSameOrigin(uri) || string.Equals(rawUri, "about:blank", StringComparison.OrdinalIgnoreCase)) return ToastNavigation.Allow;
        return isUserInitiated && uri.Scheme.ToLowerInvariant() is "https" or "http" or "mailto"
            ? ToastNavigation.OpenExternal
            : ToastNavigation.Block;
    }

    /// <summary>No <c>window.open</c> from a notification: a web link goes to the browser, anything else is dropped.
    /// Returns the URL to open, or null.</summary>
    public static Uri? NewWindowTarget(string? rawUri) =>
        Uri.TryCreate(rawUri, UriKind.Absolute, out var uri) && uri.Scheme.ToLowerInvariant() is "https" or "http" ? uri : null;

    /// <summary>Parses a bridge message (<c>{"action": ..., "payload": {...}}</c>). Returns null when it's malformed.</summary>
    public static ToastMessage? ParseMessage(string json)
    {
        try
        {
            using var document = JsonDocument.Parse(json);
            var root = document.RootElement;
            if (root.ValueKind != JsonValueKind.Object ||
                !root.TryGetProperty("action", out var actionElement) ||
                actionElement.ValueKind != JsonValueKind.String)
            {
                return null;
            }
            JsonElement? payload = root.TryGetProperty("payload", out var p) && p.ValueKind == JsonValueKind.Object ? p : null;
            var action = actionElement.GetString() ?? "";
            return action switch
            {
                "ready" => new ToastMessage.Ready(),
                "primary" => new ToastMessage.Primary(StringField(payload, "id")),
                "dismiss" => new ToastMessage.Dismiss(StringField(payload, "reason")),
                "error" => new ToastMessage.Error(StringField(payload, "message") ?? "The page reported an error."),
                "resize" => Height(payload) is { } height ? new ToastMessage.Resize(height) : null,
                "log" => new ToastMessage.Log(StringField(payload, "message")),
                _ => new ToastMessage.Unknown(action),
            };
        }
        catch (JsonException)
        {
            return null;
        }
    }

    private static string? StringField(JsonElement? payload, string name) =>
        payload is { } p && p.TryGetProperty(name, out var v) && v.ValueKind == JsonValueKind.String ? v.GetString() : null;

    private static double? Height(JsonElement? payload) =>
        payload is { } p && p.TryGetProperty("height", out var h) && h.ValueKind == JsonValueKind.Number &&
        h.TryGetDouble(out var height) && double.IsFinite(height)
            ? height
            : null;

    /// <summary>The page height to apply: at least <paramref name="minHeight"/>, and at most what fits in the working area once the
    /// margins and the card's border, which the window adds around the page, are taken out. All in DIPs.</summary>
    public static double ClampPageHeight(double requested, double workAreaHeight, double margin, double border, double minHeight)
    {
        var available = workAreaHeight - 2 * margin - border;
        return Math.Clamp(requested, minHeight, Math.Max(minHeight, available));
    }

    /// <summary>
    /// Classifies a finished navigation. WebView2 reports HTTP error responses as unsuccessful too, so the status is checked on both
    /// paths. Only the main frame is reported here, so a 401 on a subresource can't fail the toast.
    /// </summary>
    public static ToastLoad OnNavigationCompleted(bool isSuccess, bool isCancelled, int? httpStatus, string errorStatus)
    {
        if (!isSuccess && isCancelled) return new ToastLoad.Ignore();
        if (httpStatus is >= 400) return new ToastLoad.Fail(new ToastOutcome.HttpError(httpStatus.Value));
        if (!isSuccess) return new ToastLoad.Fail(new ToastOutcome.LoadFailed(errorStatus));
        return new ToastLoad.Probe();
    }

    /// <summary>
    /// Interprets the content probe's result. Finishing a navigation is not proof there is anything worth showing: some refusals land
    /// on an empty document, an empty 200 looks the same, and Fleet serves 200 with error copy when the device token has expired.
    /// Returns null when the page can be shown.
    /// </summary>
    public static ToastOutcome? FromProbe(string probe) => probe switch
    {
        "\"empty\"" => new ToastOutcome.LoadFailed("Page loaded but rendered no content."),
        "\"error\"" => new ToastOutcome.ContentError("Page reported an error; the device token may have expired."),
        _ => null,
    };
}
