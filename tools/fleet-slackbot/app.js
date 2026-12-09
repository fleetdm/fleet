const { App } = require("@slack/bolt");
const config = require("./config");
const GitHubClient = require("./github-client");
const ClaudeClient = require("./claude-client");
const McpClient = require("./mcp-client");
const { SkillLoader, REFERENCES } = require("./skill");
const { registerHandlers } = require("./slack-handlers");
const { createWebhookHandler } = require("./webhook-handler");
const { MaintainedAppsCatalog, maintainedAppTool } = require("./maintained-apps");

const github = new GitHubClient({
  token: config.github.token,
  repo: config.github.repo,
  baseBranch: config.github.baseBranch,
  gitopsBasePath: config.github.gitopsBasePath,
});

const mcpClient = new McpClient({
  url: config.mcp.url,
  authToken: config.mcp.authToken,
  toolTimeoutMs: config.mcp.toolTimeoutMs,
});

// Register local tool: read_gitops_file
// This lets Claude read any file from the GitOps repo via the GitHub API,
// without needing to add GitHub access to the MCP server.
mcpClient.addLocalTool(
  {
    name: "read_gitops_file",
    description:
      "Read the contents of a file from the GitOps repository (it-and-security/ directory). " +
      "Use this to inspect existing configuration files before proposing changes. " +
      "The path should be relative to the gitops root, e.g. 'fleets/workstations.yml' or 'lib/macos/policies/update-1password.yml'.",
    input_schema: {
      type: "object",
      properties: {
        path: {
          type: "string",
          description: "File path relative to the gitops root (e.g. 'fleets/workstations.yml')",
        },
      },
      required: ["path"],
    },
  },
  async (args) => {
    const normalized = require("path").posix.normalize(args.path);
    if (normalized.includes("..") || require("path").posix.isAbsolute(normalized) ||
        !(normalized === "default.yml" || normalized.startsWith("fleets/") || normalized.startsWith("lib/"))) {
      return `Error: Invalid path (must be under default.yml, fleets/, or lib/): ${args.path}`;
    }
    const filePath = `${config.github.gitopsBasePath}/${normalized}`;
    const content = await github.getFileContent(filePath);
    if (content === null) {
      return `Error: File not found: ${args.path}`;
    }
    return content;
  }
);

const skillLoader = new SkillLoader(github);

mcpClient.addLocalTool(
  {
    name: "read_skill_reference",
    description:
      "Read one of the fleet-gitops skill's reference files. Read the one that matches your task " +
      "before writing a profile, policy, report, label, script, or software change.",
    input_schema: {
      type: "object",
      properties: {
        name: { type: "string", enum: REFERENCES },
      },
      required: ["name"],
    },
  },
  async (args) => skillLoader.getReference(args.name)
);

// Register local tool: find_fleet_maintained_app
// Lets Claude confirm an app slug exists before proposing a patch policy.
const { definition: fmaToolDef, handler: fmaToolHandler } = maintainedAppTool(
  new MaintainedAppsCatalog({ url: config.maintainedApps.catalogUrl })
);
mcpClient.addLocalTool(fmaToolDef, fmaToolHandler);

const claude = new ClaudeClient({
  apiKey: config.anthropic.apiKey,
  model: config.anthropic.model,
  maxToolCalls: config.anthropic.maxToolCalls,
  mcpClient,
  skillLoader,
});

const app = new App({
  token: config.slack.botToken,
  socketMode: true,
  appToken: config.slack.appToken,
  processBeforeResponse: false,
  customRoutes: [
    {
      path: "/healthz",
      method: "GET",
      handler: (_req, res) => {
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ ok: true }));
      },
    },
    {
      path: "/github/webhook",
      method: "POST",
      handler: createWebhookHandler(config, github, claude),
    },
  ],
  installerOptions: {
    port: config.webhook.port,
  },
});

registerHandlers(app, config, github, claude);

(async () => {
  // Connect to the Fleet MCP server before starting
  try {
    await mcpClient.connect();
  } catch (err) {
    console.warn(`[mcp] Warning: Could not connect to Fleet MCP server at ${config.mcp.url}: ${err.message}`);
    console.warn("[mcp] The bot will start but Fleet tool queries will not be available.");
  }

  await app.start();
  console.log("Fleet is running!");
  console.log(`  Repo: ${config.github.repo}`);
  console.log(`  Branch: ${config.github.baseBranch}`);
  console.log(`  Path: ${config.github.gitopsBasePath}`);
  console.log(`  Model: ${config.anthropic.model}`);
  console.log(`  MCP: ${config.mcp.url}`);
  console.log(`  Webhook: /github/webhook (port ${config.webhook.port})`);
  console.log(`  CI auto-fix: ${config.ci.autoFix ? `enabled (check: ${config.ci.checkName})` : "disabled"}`);
  console.log("\nListening for /fleet commands, @mentions, and GitHub webhooks...");
})();
