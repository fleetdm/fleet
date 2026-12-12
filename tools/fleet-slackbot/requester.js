// Resolve the Slack user who asked into a name and email, so "my host" can be
// matched to their devices. Fleet maps hosts to people by email (IdP, SCIM,
// Google Chrome profiles), and the MCP get_endpoints `query` filter searches
// those emails, so the Slack profile email is the join key.

const DEFAULT_TTL_MS = 60 * 60 * 1000;

// Slack display names are user-editable. Keep only what a name or address
// needs, so a profile field can't add lines or markup to the prompt.
function clean(value, max) {
  if (typeof value !== "string") return "";
  return value.replace(/[\r\n<>`]/g, " ").replace(/\s+/g, " ").trim().slice(0, max);
}

/**
 * Returns async (client, userId) => { name, email } | null.
 * Needs the users:read and users:read.email bot scopes. Results (including
 * misses) are cached per user so a busy thread costs one users.info call.
 */
function createRequesterLookup({ ttlMs = DEFAULT_TTL_MS, now = Date.now } = {}) {
  const cache = new Map();

  return async function lookupRequester(client, userId) {
    if (!userId) return null;

    const hit = cache.get(userId);
    if (hit && now() - hit.at < ttlMs) return hit.value;

    let value = null;
    try {
      const res = await client.users.info({ user: userId });
      const user = res && res.user;
      if (user && !user.is_bot && !user.deleted) {
        const profile = user.profile || {};
        const email = clean(profile.email, 254).toLowerCase();
        const name = clean(profile.real_name || user.real_name || profile.display_name || user.name, 100);
        value = email || name ? { name, email } : null;
      }
    } catch (err) {
      // Most likely a missing users:read / users:read.email scope. The bot
      // still works; it just can't resolve "my host".
      console.warn(`[requester] users.info failed for ${userId}: ${err.data?.error || err.message}`);
    }

    cache.set(userId, { at: now(), value });
    return value;
  };
}

/**
 * Prompt section describing who is asking. Comes from Slack's API, not from
 * the message text, so it is placed outside the untrusted user-input block.
 */
function formatRequesterSection(requester) {
  if (!requester || !requester.email) {
    return "## Requester\n\nThe requester's email is unknown. If they ask about \"my host\" or \"my device\", ask for the hostname or serial number.\n\n";
  }
  const name = requester.name ? `${requester.name} ` : "";
  return `## Requester\n\nThis request is from ${name}(${requester.email}), as reported by Slack's user API. When they say "my host", "my laptop", "my Mac", "my device" or similar, these are the hosts mapped to this email in Fleet.\n\n`;
}

module.exports = { createRequesterLookup, formatRequesterSection };
