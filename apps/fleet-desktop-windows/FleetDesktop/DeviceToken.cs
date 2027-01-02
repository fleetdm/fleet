using System.IO;

namespace FleetDesktop;

/// <summary>What to do after a page failed to load.</summary>
internal enum TokenRecovery
{
    /// <summary>The token rotated: reload the page with the new one.</summary>
    Reload,

    /// <summary>Same token: try again after a short delay.</summary>
    Retry,

    /// <summary>Out of retries; the counter is reset for the next failure.</summary>
    GiveUp,
}

/// <summary>
/// The device token orbit writes to its <c>identifier</c> file, and the retry budget for failed loads. Thread-safe: the token is
/// read on the UI thread, by the refresh timer and by background fetches.
/// </summary>
internal sealed class DeviceToken
{
    public const int MaxRetryAttempts = 3;

    private readonly object _lock = new();
    private string? _current;
    private int _retryCount;

    public string? Current
    {
        get { lock (_lock) return _current; }
    }

    /// <summary>Adopts <paramref name="token"/> if it's valid and differs from the current one, resetting the retry budget.
    /// Returns true when the token changed.</summary>
    public bool Update(string? token)
    {
        if (!FleetUrls.IsValidToken(token)) return false;
        lock (_lock)
        {
            if (token == _current) return false;
            _current = token;
            _retryCount = 0;
            return true;
        }
    }

    /// <summary>Decides how to recover from a failed load, given the token just re-read from disk.</summary>
    public TokenRecovery OnLoadFailed(string? freshToken)
    {
        if (Update(freshToken)) return TokenRecovery.Reload;
        lock (_lock)
        {
            if (_retryCount < MaxRetryAttempts)
            {
                _retryCount++;
                return TokenRecovery.Retry;
            }
            _retryCount = 0;
            return TokenRecovery.GiveUp;
        }
    }

    /// <summary>Restores the full retry budget, for when a recovery is abandoned before it succeeds or gives up.</summary>
    public void ResetRetries()
    {
        lock (_lock) _retryCount = 0;
    }

    /// <summary>Reads a token file. Returns null when it's missing, unreadable or doesn't look like a device token.</summary>
    public static string? Read(string path)
    {
        try
        {
            if (!File.Exists(path)) return null;
            var token = File.ReadAllText(path).Trim('\r', '\n', ' ', '\t');
            return FleetUrls.IsValidToken(token) ? token : null;
        }
        catch
        {
            return null;
        }
    }
}
