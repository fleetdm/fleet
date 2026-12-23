using System.Text.Json;
using System.Text.Json.Serialization;

namespace FleetDesktop;

/// <summary>The badge count from Fleet's device <c>desktop</c> endpoint.</summary>
internal static class DesktopSummary
{
    /// <summary>
    /// Failing policies shown to the end user, ignoring ones the IT admin hid. Servers older than the hidden-policies feature don't
    /// send that count, so it falls back to the total. Returns null for a body that isn't the expected JSON.
    /// </summary>
    public static int? FailingCount(string json)
    {
        try
        {
            var data = JsonSerializer.Deserialize<Response>(json);
            return data == null ? null : data.FailingUnhiddenPoliciesCount ?? data.FailingPoliciesCount;
        }
        catch (JsonException)
        {
            return null;
        }
    }

    private sealed class Response
    {
        [JsonPropertyName("failing_policies_count")]
        public int FailingPoliciesCount { get; set; }

        [JsonPropertyName("failing_unhidden_policies_count")]
        public int? FailingUnhiddenPoliciesCount { get; set; }
    }
}
