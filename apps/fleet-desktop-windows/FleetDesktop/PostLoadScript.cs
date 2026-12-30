using System;

namespace FleetDesktop;

/// <summary>
/// The script that clicks a self-service button for fleet://update_all and fleet://install_all, run once a Fleet page has loaded. When
/// Fleet requires a sign-in, its page loads first and then goes to the identity provider, taking a script that already started with it.
/// The script is queued again then, for the page that loads after the sign-in. UI thread only.
/// </summary>
internal sealed class PostLoadScript
{
    /// <summary>How long the scripts look for their button. Past that they are done, and a later sign-in must not click it again.</summary>
    public static readonly TimeSpan SearchTime = TimeSpan.FromSeconds(30);

    private readonly Func<DateTime> _utcNow;
    private string? _queued;
    private string? _started;
    private DateTime _startedAt;

    public PostLoadScript(Func<DateTime>? utcNow = null)
    {
        _utcNow = utcNow ?? (() => DateTime.UtcNow);
    }

    public void Queue(string js)
    {
        _queued = js;
        _started = null;
    }

    /// <summary>The script to run on the page that just loaded, or null.</summary>
    public string? Take()
    {
        if (_queued is not { } js) return null;
        _queued = null;
        _started = js;
        _startedAt = _utcNow();
        return js;
    }

    /// <summary>The page is leaving for the identity provider.</summary>
    public void OnSignInStarted()
    {
        if (_started is not { } js) return;
        _started = null;
        if (_utcNow() - _startedAt <= SearchTime) _queued ??= js;
    }
}
