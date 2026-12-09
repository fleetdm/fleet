// Search Fleet's public catalog of Fleet-maintained apps, so the bot can tell
// whether widely installed software can get a `type: patch` policy (which
// needs a fleet_maintained_app_slug) before proposing one.

const DEFAULT_CATALOG_URL =
  "https://raw.githubusercontent.com/fleetdm/fleet/main/ee/maintained-apps/outputs/apps.json";
const DEFAULT_TTL_MS = 6 * 60 * 60 * 1000;
const MAX_RESULTS = 25;

function normalize(s) {
  return String(s || "").toLowerCase().replace(/[^a-z0-9]+/g, " ").trim();
}

class MaintainedAppsCatalog {
  constructor({ url = DEFAULT_CATALOG_URL, ttlMs = DEFAULT_TTL_MS, fetchImpl = fetch, now = Date.now } = {}) {
    this.url = url;
    this.ttlMs = ttlMs;
    this.fetchImpl = fetchImpl;
    this.now = now;
    this._apps = null;
    this._at = 0;
  }

  async _load() {
    if (this._apps && this.now() - this._at < this.ttlMs) return this._apps;
    const res = await this.fetchImpl(this.url);
    if (!res.ok) throw new Error(`catalog fetch failed: HTTP ${res.status}`);
    const body = await res.json();
    const apps = Array.isArray(body) ? body : body.apps;
    if (!Array.isArray(apps)) throw new Error("catalog has no apps list");
    this._apps = apps;
    this._at = this.now();
    return apps;
  }

  /**
   * Find catalog entries whose name, slug or bundle ID / product name match.
   * Exact name matches sort first. platform is "darwin" or "windows".
   */
  async search(query, platform) {
    const q = normalize(query);
    if (!q) return [];
    const apps = await this._load();
    const matches = apps.filter((a) => {
      if (platform && a.platform !== platform) return false;
      return [a.name, a.slug, a.unique_identifier].some((f) => normalize(f).includes(q));
    });
    // Exact names first, then shorter names, so "Visual Studio Code" ranks
    // the main build above its "(ARM64)" or "Insiders" variants.
    matches.sort(
      (a, b) =>
        (normalize(b.name) === q) - (normalize(a.name) === q) ||
        String(a.name).length - String(b.name).length
    );
    return matches.slice(0, MAX_RESULTS).map((a) => ({
      name: a.name,
      slug: a.slug,
      platform: a.platform,
      unique_identifier: a.unique_identifier,
    }));
  }
}

/**
 * Tool definition and handler for McpClient.addLocalTool.
 */
function maintainedAppTool(catalog) {
  return {
    definition: {
      name: "find_fleet_maintained_app",
      description:
        "Search Fleet's catalog of Fleet-maintained apps by software name (e.g. 'Microsoft Edge'). " +
        "Returns each match's slug (e.g. 'microsoft-edge/darwin'), platform, and bundle ID or Windows product name. " +
        "Use it to check whether software can get a `type: patch` policy before proposing one. " +
        "An empty result means Fleet doesn't maintain that app.",
      input_schema: {
        type: "object",
        properties: {
          query: { type: "string", description: "Software name, slug, or bundle ID to search for" },
          platform: { type: "string", enum: ["darwin", "windows"], description: "Optional platform filter" },
        },
        required: ["query"],
      },
    },
    handler: async (args) => {
      try {
        const results = await catalog.search(args.query, args.platform);
        if (results.length === 0) return `No Fleet-maintained app matches "${args.query}".`;
        return JSON.stringify(results, null, 2);
      } catch (err) {
        return `Error: could not read the Fleet-maintained app catalog (${err.message}).`;
      }
    },
  };
}

module.exports = { MaintainedAppsCatalog, maintainedAppTool, DEFAULT_CATALOG_URL };
