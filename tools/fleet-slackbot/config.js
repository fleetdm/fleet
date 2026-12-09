require("dotenv").config();

const config = {
  slack: {
    botToken: process.env.SLACK_BOT_TOKEN,
    appToken: process.env.SLACK_APP_TOKEN,
  },
  github: {
    token: process.env.GITHUB_TOKEN,
    repo: process.env.GITHUB_REPO || "fleetdm/fleet",
    baseBranch: process.env.GITHUB_BASE_BRANCH || "main",
    gitopsBasePath: process.env.GITOPS_BASE_PATH || "it-and-security",
    botUsername: process.env.GITHUB_BOT_USERNAME,
  },
  anthropic: {
    apiKey: process.env.ANTHROPIC_API_KEY,
    model: process.env.ANTHROPIC_MODEL || "claude-opus-5-5",
    maxToolCalls: parseInt(process.env.MAX_TOOL_CALLS || "100", 10),
  },
  webhook: {
    secret: process.env.GITHUB_WEBHOOK_SECRET,
    port: parseInt(process.env.PORT || "3000", 10),
  },
  ci: {
    checkName: process.env.GITOPS_CI_CHECK_NAME || "fleet-gitops",
    autoFix: process.env.CI_AUTO_FIX !== "false",
  },
  mcp: {
    url: process.env.FLEET_MCP_URL,
    authToken: process.env.FLEET_MCP_AUTH_TOKEN,
    // The SDK's 60s default is too short for live queries.
    toolTimeoutMs: Number(process.env.FLEET_MCP_TOOL_TIMEOUT_MS || "240000"),
  },
  maintainedApps: {
    // Optional: point at a mirror if the bot can't reach GitHub.
    catalogUrl: process.env.FLEET_MAINTAINED_APPS_URL || undefined,
  },
};

if (!Number.isSafeInteger(config.mcp.toolTimeoutMs) || config.mcp.toolTimeoutMs <= 0) {
  console.error(
    `Invalid FLEET_MCP_TOOL_TIMEOUT_MS: ${process.env.FLEET_MCP_TOOL_TIMEOUT_MS} (must be a positive integer of milliseconds)`
  );
  process.exit(1);
}

// Validate required env vars
const required = [
  ["SLACK_BOT_TOKEN", config.slack.botToken],
  ["SLACK_APP_TOKEN", config.slack.appToken],
  ["GITHUB_TOKEN", config.github.token],
  ["GITHUB_BOT_USERNAME", config.github.botUsername],
  ["ANTHROPIC_API_KEY", config.anthropic.apiKey],
  ["GITHUB_WEBHOOK_SECRET", config.webhook.secret],
  ["FLEET_MCP_URL", config.mcp.url],
  ["FLEET_MCP_AUTH_TOKEN", config.mcp.authToken],
];

for (const [name, value] of required) {
  if (!value) {
    console.error(`Missing required environment variable: ${name}`);
    process.exit(1);
  }
}

module.exports = config;
