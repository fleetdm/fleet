namespace FleetDesktop;

/// <summary>How a toast ended. Port of the macOS ToastOutcome.</summary>
internal abstract record ToastOutcome
{
    /// <summary>The user activated the page's primary action.</summary>
    public sealed record PrimaryAction(string? Id) : ToastOutcome;

    /// <summary>The user dismissed the toast.</summary>
    public sealed record Dismissed(string? Reason) : ToastOutcome;

    /// <summary>The display timeout expired with no interaction.</summary>
    public sealed record TimedOut : ToastOutcome;

    /// <summary>The page never reached first paint. Nothing was shown.</summary>
    public sealed record LoadFailed(string Detail) : ToastOutcome;

    /// <summary>The page returned an HTTP error status on the main frame. Nothing was shown.</summary>
    public sealed record HttpError(int Status) : ToastOutcome;

    /// <summary>The page loaded with HTTP 200 but rendered Fleet's error copy, which is what an expired device token looks like.
    /// Nothing was shown.</summary>
    public sealed record ContentError(string Detail) : ToastOutcome;

    /// <summary>No display is attached, so there is nothing to draw on. Nothing was shown.</summary>
    public sealed record NoDisplay : ToastOutcome;

    /// <summary>
    /// The exit code the <c>notify</c> command reports for this outcome, with a message. <c>WasShown</c> is true for outcomes that
    /// follow a displayed toast: their code was already sent when the toast appeared, so the message is only logged.
    /// </summary>
    public (ExitCode Code, string Message, bool WasShown) Result => this switch
    {
        PrimaryAction primary => (ExitCode.Displayed, $"primary action{(primary.Id != null ? $" id={primary.Id}" : "")}", true),
        Dismissed dismissed => (ExitCode.Displayed, $"dismissed{(dismissed.Reason != null ? $" reason={dismissed.Reason}" : "")}", true),
        TimedOut => (ExitCode.Displayed, "display timeout expired", true),
        LoadFailed failed => (ExitCode.LoadFailed, $"Page did not load: {failed.Detail}", false),
        HttpError http => (ExitCode.HttpError, $"Page returned HTTP {http.Status}.", false),
        ContentError content => (ExitCode.HttpError, content.Detail, false),
        NoDisplay => (ExitCode.NoDisplay, "No display is attached.", false),
        _ => (ExitCode.InternalError, "Unknown toast outcome.", false),
    };
}
