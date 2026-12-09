const { Client } = require("@modelcontextprotocol/sdk/client/index.js");
const { StreamableHTTPClientTransport } = require("@modelcontextprotocol/sdk/client/streamableHttp.js");

// Maximum characters to return from any single tool call.
// Keeps tool results from blowing up the Claude context window.
const MAX_TOOL_RESULT_CHARS = 20000;

// Cutting between the two halves of a surrogate pair (an emoji, say) leaves a
// lone surrogate, and the Anthropic API rejects the request as invalid JSON.
function truncate(text, maxChars) {
  const last = text.charCodeAt(maxChars - 1);
  const endsOnHighSurrogate = last >= 0xd800 && last <= 0xdbff;
  return text.slice(0, endsOnHighSurrogate ? maxChars - 1 : maxChars);
}

// Only this error proves the MCP server never started the call, so retrying
// can't run it twice (e.g. a second live query).
function wasNeverAccepted(err) {
  return err.message === "Not connected";
}

class McpClient {
  constructor({ url, authToken, toolTimeoutMs }) {
    this.url = url;
    this.authToken = authToken;
    this.toolTimeoutMs = toolTimeoutMs;
    this.client = null;
    this.tools = [];
    this._localTools = new Map(); // name → { definition, handler }
    this._connected = false;
  }

  /**
   * Register a local tool handled by fleet-slackbot (not forwarded to MCP server).
   * @param {object} definition - Anthropic-format tool definition { name, description, input_schema }
   * @param {function} handler  - async (args) => string
   */
  addLocalTool(definition, handler) {
    this._localTools.set(definition.name, { definition, handler });
  }

  /**
   * Connect to the MCP server and discover available tools.
   * Safe to call multiple times — reconnects if the connection dropped.
   */
  async connect() {
    if (this._connected) return;

    console.log(`[mcp] Connecting to ${this.url}...`);
    const headers = {};
    if (this.authToken) {
      headers.Authorization = `Bearer ${this.authToken}`;
    }
    const transport = new StreamableHTTPClientTransport(new URL(this.url), {
      requestInit: { headers },
    });

    this.client = new Client({ name: "fleet-slackbot", version: "1.0.0" });
    await this.client.connect(transport);

    // Mark disconnected when the transport closes so we can auto-reconnect
    this.client.onclose = () => {
      console.log("[mcp] Connection closed, will reconnect on next tool call");
      this._connected = false;
    };

    const { tools } = await this.client.listTools();
    this.tools = tools;
    this._connected = true;
    console.log(`[mcp] Connected. ${tools.length} tools available: ${tools.map((t) => t.name).join(", ")}`);
  }

  /**
   * Return tool definitions formatted for the Anthropic API tools parameter.
   */
  getAnthropicTools() {
    const remoteTools = this.tools.map((tool) => ({
      name: tool.name,
      description: tool.description || "",
      input_schema: tool.inputSchema,
    }));
    const localTools = [...this._localTools.values()].map((t) => t.definition);
    return [...remoteTools, ...localTools];
  }

  /**
   * Call a tool on the MCP server and return the result as a string.
   */
  async callTool(name, args) {
    // Check local tools first
    const local = this._localTools.get(name);
    if (local) {
      console.log(`[mcp] Calling local tool: ${name}(${JSON.stringify(args).slice(0, 200)})`);
      const text = await local.handler(args);
      console.log(`[mcp] Local tool ${name} returned ${text.length} chars`);
      return text;
    }

    if (!this._connected) {
      console.log("[mcp] Not connected, attempting to reconnect...");
      try {
        await this.connect();
      } catch (err) {
        throw new Error(`[mcp] Not connected and reconnect failed: ${err.message}`);
      }
    }
    console.log(`[mcp] Calling tool: ${name}(${JSON.stringify(args).slice(0, 200)})`);
    const options = this.toolTimeoutMs ? { timeout: this.toolTimeoutMs } : undefined;
    let result;
    try {
      result = await this.client.callTool({ name, arguments: args }, undefined, options);
    } catch (err) {
      if (!wasNeverAccepted(err)) {
        throw err;
      }
      console.warn(
        `[mcp] Tool call was not accepted (${err.message}), reconnecting and retrying...`
      );
      this._connected = false;
      await this.connect();
      result = await this.client.callTool({ name, arguments: args }, undefined, options);
    }

    // MCP returns content as an array of content blocks
    const textParts = (result.content || [])
      .filter((c) => c.type === "text")
      .map((c) => c.text);

    let text = textParts.join("\n");
    if (text.length > MAX_TOOL_RESULT_CHARS) {
      console.warn(`[mcp] Tool ${name} returned ${text.length} chars, truncating to ${MAX_TOOL_RESULT_CHARS}`);
      text = truncate(text, MAX_TOOL_RESULT_CHARS) + `\n\n[… truncated from ${text.length} chars. Use filters or more specific queries to narrow results.]`;
    }
    console.log(`[mcp] Tool ${name} returned ${text.length} chars`);
    return text;
  }

  /**
   * Disconnect from the MCP server.
   */
  async disconnect() {
    if (this.client) {
      try {
        await this.client.close();
      } catch {
        // ignore close errors
      }
      this._connected = false;
      console.log("[mcp] Disconnected");
    }
  }
}

module.exports = McpClient;
