const { test } = require("node:test");
const assert = require("node:assert/strict");
const { ActivityLog, cleanName, formatRequesterLine, describeRequester, formatPrCreatedText } = require("./slack-handlers");

test("activity log fits in a chat.update message", () => {
  const log = new ActivityLog();
  const sql = "SELECT 'CIS check' AS chk, 1 AS pass UNION ALL ".repeat(50);
  for (let i = 0; i < 100; i++) {
    log.addToolCall("run_live_query", { host_ids: "1374", sql });
  }
  const text = log.format();
  assert.ok(text.length <= 4000, `got ${text.length} chars`);
  assert.match(text, /…and \d+ more$/);
});

test("short activity log is unchanged", () => {
  const log = new ActivityLog();
  log.addToolCall("get_host", { identifier: "mitch" });
  log.addToolCall("get_fleets", {});
  assert.equal(log.format(), ":mag: *Tools used:*\n• `get_host` — identifier=mitch\n• `get_fleets`");
});

function fakeSlack({ user, permalink } = {}) {
  return {
    users: {
      info: async () => {
        if (!user) throw new Error("missing_scope");
        return { user };
      },
    },
    chat: {
      getPermalink: async ({ channel, message_ts }) => {
        if (!permalink) throw new Error("channel_not_found");
        return { permalink: `${permalink}/${channel}/p${message_ts}` };
      },
    },
  };
}

test("requester line names the person and links to the Slack thread", async () => {
  const line = await describeRequester({
    client: fakeSlack({ user: { real_name: "Ada Lovelace" }, permalink: "https://example.slack.com/archives" }),
    userId: "U1",
    channelId: "C1",
    messageTs: "1.2",
    logPrefix: "[test]",
  });
  assert.equal(line, "Requested by Ada Lovelace in [this Slack thread](https://example.slack.com/archives/C1/p1.2).");
});

test("requester line has no link for a DM", async () => {
  const line = await describeRequester({
    client: fakeSlack({ user: { profile: { display_name: "ada" } }, permalink: "https://example.slack.com/archives" }),
    userId: "U1",
    channelId: "D1",
    messageTs: "1.2",
    logPrefix: "[test]",
  });
  assert.equal(line, "Requested by ada in a Slack direct message.");
});

test("requester line survives failed Slack lookups", async () => {
  const warn = console.warn;
  console.warn = () => {};
  try {
    const line = await describeRequester({
      client: fakeSlack(),
      userId: "U1",
      channelId: "C1",
      messageTs: "1.2",
      logPrefix: "[test]",
    });
    assert.equal(line, "Requested in Slack.");
  } finally {
    console.warn = warn;
  }
  assert.equal(
    formatRequesterLine({ name: "", url: "https://example.slack.com/x", dm: false }),
    "Requested in [this Slack thread](https://example.slack.com/x)."
  );
});

test("requester line does not wait on a Slack lookup that hangs", async () => {
  const warn = console.warn;
  console.warn = () => {};
  try {
    const client = fakeSlack({ user: { real_name: "Ada Lovelace" } });
    client.chat.getPermalink = () => new Promise(() => {});
    const line = await describeRequester({
      client,
      userId: "U1",
      channelId: "C1",
      messageTs: "1.2",
      logPrefix: "[test]",
      timeoutMs: 20,
    });
    assert.equal(line, "Requested by Ada Lovelace in Slack.");
  } finally {
    console.warn = warn;
  }
});

test("requester line falls back to the display name when the full name has no usable characters", async () => {
  const line = await describeRequester({
    client: fakeSlack({ user: { real_name: "🚀", profile: { display_name: "ada" } } }),
    userId: "U1",
    channelId: "D1",
    messageTs: "1.2",
    logPrefix: "[test]",
  });
  assert.equal(line, "Requested by ada in a Slack direct message.");
});

test("requester name that looks like a web address is not turned into a link", () => {
  assert.equal(
    formatRequesterLine({ name: "www.example.com", url: null, dm: true }),
    "Requested by www\\.example.com in a Slack direct message."
  );
});

test("requester name cannot carry markdown or an @mention", () => {
  assert.equal(cleanName("@octocat [x](https://example.com)\n# hi"), "octocat xhttpsexample.com hi");
  assert.equal(cleanName("  Zoë  O'Brien-Smith Jr. "), "Zoë O'Brien-Smith Jr.");
  assert.equal(cleanName(undefined), "");
});

test("PR link still works when the title has characters Slack treats as markup", () => {
  const text = formatPrCreatedText("https://github.com/fleetdm/fleet/pull/1", {
    prTitle: "Add low disk space (<20% free) reports to Workstations",
    summary: "Returns hosts with <20% free & >80% used.",
    changes: [{ filePath: "lib/all/reports/low-disk.yml", changeDescription: "New report for <20% free" }],
  });
  assert.equal(
    text,
    ":white_check_mark: *<https://github.com/fleetdm/fleet/pull/1|Add low disk space (&lt;20% free) reports to Workstations>*\n\n" +
      "Returns hosts with &lt;20% free &amp; &gt;80% used.\n\n" +
      "*Files changed:*\n• `lib/all/reports/low-disk.yml` — New report for &lt;20% free"
  );
});
