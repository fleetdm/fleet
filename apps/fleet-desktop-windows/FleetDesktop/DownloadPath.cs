using System;
using System.IO;

namespace FleetDesktop;

/// <summary>Where a download from the Fleet page is saved.</summary>
internal static class DownloadPath
{
    /// <summary>
    /// Puts the file in <paramref name="downloadsDir"/> under a name that doesn't overwrite an existing file. Only the last path
    /// component of WebView2's suggested path is kept, so a server-supplied filename can't steer the file elsewhere.
    /// </summary>
    public static string Choose(string downloadsDir, string? suggestedPath, Func<string, bool> exists)
    {
        // Split on every separator rather than use Path.GetFileName, which splits on backslashes only on Windows.
        var fileName = (suggestedPath ?? "").Split('\\', '/', ':')[^1];
        if (string.IsNullOrEmpty(fileName) || fileName is "." or "..")
        {
            fileName = "download";
        }
        var dest = Path.Combine(downloadsDir, fileName);
        var baseName = Path.GetFileNameWithoutExtension(fileName);
        var extension = Path.GetExtension(fileName);
        for (var counter = 1; exists(dest) && counter < 1000; counter++)
        {
            dest = Path.Combine(downloadsDir, $"{baseName} ({counter}){extension}");
        }
        return dest;
    }
}
