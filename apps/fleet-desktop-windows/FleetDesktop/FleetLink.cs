using System;

namespace FleetDesktop;

internal enum FleetLinkKind
{
    /// <summary>Open a device page, or just show the window when the page is unknown.</summary>
    Page,

    /// <summary>Ask Fleet to refetch the host's details.</summary>
    Refetch,

    /// <summary>Click the self-service page's "Update all" button.</summary>
    UpdateAll,

    /// <summary>Click the self-service page's "Install all" button, optionally filtered to a category.</summary>
    InstallAll,
}

/// <summary>A parsed <c>fleet://</c> link.</summary>
internal sealed record FleetLink(FleetLinkKind Kind, string? Page = null, string? CategoryId = null)
{
    /// <summary>Parses a <c>fleet://</c> URL. Returns null for anything that isn't one.</summary>
    public static FleetLink? Parse(string? url)
    {
        if (!Uri.TryCreate(url, UriKind.Absolute, out var uri) || !string.Equals(uri.Scheme, "fleet", StringComparison.OrdinalIgnoreCase))
        {
            return null;
        }
        // The dash spellings are accepted like in the macOS app.
        return uri.Host.ToLowerInvariant() switch
        {
            "refetch" => new FleetLink(FleetLinkKind.Refetch),
            "update_all" or "update-all" => new FleetLink(FleetLinkKind.UpdateAll),
            "install_all" or "install-all" => new FleetLink(FleetLinkKind.InstallAll, CategoryId: FleetUrls.ExtractCategoryId(uri)),
            var host => new FleetLink(FleetLinkKind.Page, Page: FleetUrls.IsValidPage(host) ? host : null),
        };
    }
}

/// <summary>Which in-page button the first load clicks.</summary>
internal enum LaunchScript
{
    None,
    UpdateAll,
    InstallAll,
}

/// <summary>What the window opens with once setup finishes.</summary>
internal sealed record LaunchPlan(string Page, string? CategoryId, bool Refetch, LaunchScript Script);

/// <summary>
/// Links that arrive before the window exists, applied once setup finishes so a deep link received during startup isn't dropped.
/// Thread-safe: links arrive on the UI thread while setup runs on a worker.
/// </summary>
internal sealed class PendingLinks
{
    private readonly object _lock = new();
    private string? _page;
    private bool _refetch;
    private bool _updateAll;
    private bool _installAll;
    private string? _installAllCategoryId;

    public void Add(FleetLink link)
    {
        lock (_lock)
        {
            switch (link.Kind)
            {
                case FleetLinkKind.Refetch:
                    _refetch = true;
                    break;
                case FleetLinkKind.UpdateAll:
                    _updateAll = true;
                    break;
                case FleetLinkKind.InstallAll:
                    _installAll = true;
                    _installAllCategoryId = link.CategoryId;
                    break;
                default:
                    _page = link.Page;
                    break;
            }
        }
    }

    /// <summary>Returns the plan for the first load and clears what was queued.</summary>
    public LaunchPlan Take()
    {
        lock (_lock)
        {
            // Update all and Install all need the self-service page, where their buttons are.
            var page = _updateAll || _installAll ? "self-service" : _page ?? "self-service";
            var script = _updateAll ? LaunchScript.UpdateAll : _installAll ? LaunchScript.InstallAll : LaunchScript.None;
            var plan = new LaunchPlan(page, _installAll ? _installAllCategoryId : null, _refetch, script);
            _page = null;
            _refetch = _updateAll = _installAll = false;
            _installAllCategoryId = null;
            return plan;
        }
    }
}
