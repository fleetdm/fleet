const { test } = require("node:test");
const assert = require("node:assert/strict");
const { MaintainedAppsCatalog, maintainedAppTool } = require("./maintained-apps");

const APPS = [
  { name: "Cribl Edge", slug: "cribl-edge/windows", platform: "windows", unique_identifier: "Cribl Edge" },
  { name: "Microsoft Edge", slug: "microsoft-edge/darwin", platform: "darwin", unique_identifier: "com.microsoft.edgemac" },
  { name: "Microsoft Edge", slug: "microsoft-edge/windows", platform: "windows", unique_identifier: "Microsoft Edge" },
];

function fakeFetch(body, calls = []) {
  return async (url) => {
    calls.push(url);
    return { ok: true, json: async () => body };
  };
}

test("matches by name and filters by platform", async () => {
  const catalog = new MaintainedAppsCatalog({ fetchImpl: fakeFetch({ apps: APPS }) });
  const results = await catalog.search("microsoft edge", "darwin");
  assert.deepEqual(results.map((r) => r.slug), ["microsoft-edge/darwin"]);
});

test("puts exact name matches before partial ones", async () => {
  const catalog = new MaintainedAppsCatalog({ fetchImpl: fakeFetch({ apps: APPS }) });
  const results = await catalog.search("edge", "windows");
  assert.equal(results.length, 2);
  const exact = await catalog.search("Cribl Edge");
  assert.equal(exact[0].slug, "cribl-edge/windows");
});

test("matches a macOS bundle ID", async () => {
  const catalog = new MaintainedAppsCatalog({ fetchImpl: fakeFetch({ apps: APPS }) });
  const results = await catalog.search("com.microsoft.edgemac");
  assert.equal(results[0].slug, "microsoft-edge/darwin");
});

test("fetches the catalog once within the TTL", async () => {
  const calls = [];
  const catalog = new MaintainedAppsCatalog({ fetchImpl: fakeFetch({ apps: APPS }, calls) });
  await catalog.search("edge");
  await catalog.search("slack");
  assert.equal(calls.length, 1);
});

test("tool reports no match and fetch failures as text, not exceptions", async () => {
  const none = maintainedAppTool(new MaintainedAppsCatalog({ fetchImpl: fakeFetch({ apps: APPS }) }));
  assert.match(await none.handler({ query: "Keynote" }), /No Fleet-maintained app matches "Keynote"/);

  const broken = maintainedAppTool(
    new MaintainedAppsCatalog({ fetchImpl: async () => ({ ok: false, status: 503 }) })
  );
  assert.match(await broken.handler({ query: "edge" }), /^Error: .*HTTP 503/);
});
