using System;
using System.IO;
using System.Text.RegularExpressions;

namespace FleetDesktop;

/// <summary>Orbit's settings as attached to its Windows service, plus where they came from (for error messages).</summary>
internal sealed record OrbitServiceConfig(string? FleetUrl, string? RootDir, string Source)
{
    internal const string ServiceName = "\"Fleet osquery\" service";

    /// <summary>
    /// Resolves the config from the service's <c>Environment</c> (REG_MULTI_SZ) and <c>ImagePath</c> values. Environment wins per value;
    /// whatever it lacks comes from the <c>--fleet-url</c> / <c>--root-dir</c> arguments in ImagePath.
    /// </summary>
    internal static OrbitServiceConfig Resolve(string[]? environment, string? imagePath)
    {
        string? url = null, root = null;
        if (environment != null)
        {
            url = NullIfBlank(EnvironmentValue(environment, "ORBIT_FLEET_URL"));
            root = NullIfBlank(EnvironmentValue(environment, "ORBIT_ROOT_DIR"));
        }

        var environmentSource = $"ORBIT_FLEET_URL in the {ServiceName}'s Environment value";
        if (url != null && root != null)
        {
            return new OrbitServiceConfig(url, root, environmentSource);
        }

        if (imagePath != null)
        {
            var source = url != null ? environmentSource : $"the --fleet-url argument in the {ServiceName}'s ImagePath";
            return new OrbitServiceConfig(
                url ?? ExtractArg(imagePath, "fleet-url"),
                root ?? ExtractArg(imagePath, "root-dir"),
                source);
        }
        if (url != null || root != null)
        {
            return new OrbitServiceConfig(url, root, environmentSource);
        }
        return new OrbitServiceConfig(null, null, $"the {ServiceName} (no configuration found)");
    }

    /// <summary>
    /// Orbit's root directory: <c>ORBIT_ROOT_DIR</c> from our own environment, then the service's, then the default install path.
    /// </summary>
    internal static string ResolveRootDir(string? fromEnvironment, string? fromService, string? programFiles)
    {
        if (!string.IsNullOrWhiteSpace(fromEnvironment)) return fromEnvironment.Trim();
        if (!string.IsNullOrWhiteSpace(fromService))
        {
            // fleetd's WiX template writes [ORBITROOT]. so the value ends in "\.". Path.Combine tolerates that, but error messages
            // read better without it.
            var root = fromService.Trim();
            if (root.EndsWith(@"\.", StringComparison.Ordinal) || root.EndsWith("/.", StringComparison.Ordinal)) root = root[..^1];
            // A drive root keeps its separator: "D:" alone means the drive's current directory.
            while (root.Length > 1 && root[^1] is '\\' or '/' && !(root.Length == 3 && root[1] == ':')) root = root[..^1];
            return root;
        }
        return Path.Combine(string.IsNullOrEmpty(programFiles) ? @"C:\Program Files" : programFiles, "Orbit");
    }

    private static string? NullIfBlank(string? value) => string.IsNullOrWhiteSpace(value) ? null : value;

    /// <summary>Looks up <c>NAME=value</c> in a REG_MULTI_SZ environment block.</summary>
    internal static string? EnvironmentValue(string[] environment, string name)
    {
        foreach (var entry in environment)
        {
            var separator = entry.IndexOf('=');
            if (separator <= 0) continue;
            if (string.Equals(entry[..separator].Trim(), name, StringComparison.OrdinalIgnoreCase))
            {
                return entry[(separator + 1)..].Trim();
            }
        }
        return null;
    }

    /// <summary>
    /// Extracts a "--name" argument value from a command-line string. Supports both quoted (--name "value with spaces") and unquoted
    /// (--name value, --name=value) forms.
    /// </summary>
    internal static string? ExtractArg(string commandLine, string name)
    {
        var escaped = Regex.Escape(name);
        // --name "value with spaces"
        var quoted = Regex.Match(commandLine, $@"--{escaped}[=\s]+""([^""]+)""");
        if (quoted.Success) return quoted.Groups[1].Value;
        // --name value-without-spaces  or  --name=value
        var bare = Regex.Match(commandLine, $@"--{escaped}[=\s]+(\S+)");
        return bare.Success ? bare.Groups[1].Value : null;
    }
}
