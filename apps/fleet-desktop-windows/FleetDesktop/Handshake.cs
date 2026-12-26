using System;
using System.IO;
using System.IO.Pipes;
using System.Text;
using System.Threading.Tasks;

namespace FleetDesktop;

/// <summary>
/// The notify parent/child channel: one line, once. Kept trivial to parse so a partial line cannot be misread as a different outcome.
/// </summary>
internal sealed class Handshake : IDisposable
{
    /// <summary>Longest line the parent accepts.</summary>
    public const int MaxLength = 4096;

    private readonly AnonymousPipeClientStream _pipe;

    public Handshake(string inheritedHandle)
    {
        _pipe = new AnonymousPipeClientStream(PipeDirection.Out, inheritedHandle);
    }

    public void Send(ExitCode code, string message)
    {
        var bytes = Encoding.UTF8.GetBytes(Encode(code, message));
        try
        {
            _pipe.Write(bytes, 0, bytes.Length);
            _pipe.Flush();
        }
        catch
        {
            // The parent has already gone (it closes the pipe once it has our line).
        }
    }

    /// <summary>The line the child sends. Newlines in the message are replaced so it can't forge extra lines.</summary>
    public static string Encode(ExitCode code, string message) =>
        $"{(int)code} {message.Replace('\r', ' ').Replace('\n', ' ')}\n";

    /// <summary>Parses a line without its newline. Returns null unless it starts with a known exit code.</summary>
    public static (ExitCode Code, string Message)? Decode(string line)
    {
        var separator = line.IndexOf(' ', StringComparison.Ordinal);
        var first = separator < 0 ? line : line[..separator];
        if (!int.TryParse(first, out var raw) || !Enum.IsDefined(typeof(ExitCode), raw))
        {
            return null;
        }
        var message = separator < 0 ? "" : line[(separator + 1)..];
        return ((ExitCode)raw, message);
    }

    /// <summary>
    /// Reads one line, or gives up after <paramref name="timeout"/>. The deadline is what keeps a wedged child from hanging the
    /// caller: every other bound lives on the child's UI thread, which is exactly what freezes if WebView2 stalls. Returns null on
    /// timeout, EOF before a newline, or a line longer than <see cref="MaxLength"/>, all of which the caller reports as an internal
    /// error.
    /// </summary>
    public static string? ReadLine(Stream stream, TimeSpan timeout)
    {
        var read = Task.Run(() =>
        {
            var data = new MemoryStream();
            var buffer = new byte[1];
            while (true)
            {
                int count;
                try
                {
                    count = stream.Read(buffer, 0, 1);
                }
                catch
                {
                    return null;
                }
                if (count <= 0) return null; // EOF before a newline: a partial line could decode as a different outcome.
                if (buffer[0] == (byte)'\n') break;
                // Checked before appending, so an over-long line is rejected rather than silently truncated into something that
                // still decodes.
                if (data.Length >= MaxLength) return null;
                data.WriteByte(buffer[0]);
            }
            return data.Length == 0 ? null : Encoding.UTF8.GetString(data.ToArray());
        });

        try
        {
            return read.Wait(timeout) ? read.Result : null;
        }
        catch
        {
            return null;
        }
    }

    public void Dispose() => _pipe.Dispose();
}
