using System;
using System.IO;
using System.Text;
using System.Threading;
using System.Threading.Tasks;

namespace FleetDesktop;

/// <summary>The message a later instance sends the running one over the single-instance pipe.</summary>
internal static class PipeMessage
{
    /// <summary>Longest message accepted from a peer. A fleet:// URL is a few dozen bytes; the cap keeps a misbehaving same-user
    /// process from making the primary buffer an unbounded stream.</summary>
    public const int MaxBytes = 8 * 1024;

    /// <summary>Reads the whole message, trimmed. Returns null when it's empty or longer than <see cref="MaxBytes"/>.</summary>
    public static async Task<string?> ReadAsync(Stream stream, CancellationToken ct)
    {
        var buffer = new byte[MaxBytes + 1];
        var total = 0;
        while (total < buffer.Length)
        {
            var read = await stream.ReadAsync(buffer.AsMemory(total, buffer.Length - total), ct).ConfigureAwait(false);
            if (read <= 0) break;
            total += read;
        }
        if (total > MaxBytes) return null;
        var message = Encoding.UTF8.GetString(buffer, 0, total).Trim();
        return message.Length == 0 ? null : message;
    }

    /// <summary>
    /// Pipe names share one machine-global namespace, so the name is scoped by user SID and session id: different users get their
    /// own pipe, and so do the same user's concurrent console and RDP sessions. Each session has its own Local\ mutex and therefore
    /// its own primary instance, which would otherwise fight over a single pipe.
    /// </summary>
    public static string PipeName(string name, string? userSid, int sessionId) => $"{name}.{userSid ?? "default"}.s{sessionId}.pipe";
}
