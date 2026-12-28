// Run with `node --test`. @types/node isn't a dependency, so tsc sees these as untyped.
// @ts-ignore
import assert from "node:assert/strict";
// @ts-ignore
import { test } from "node:test";
import type { ServerPorts, ServerProfile, Settings } from "./ipc";
import { applyPortMoves, defaultPortsForIndex, portConflictFixes } from "./servers.ts";

function server(id: string, ports: Partial<ServerPorts>, index = 0): ServerProfile {
  return { id, name: id, ports: { ...defaultPortsForIndex(index), ...ports } } as ServerProfile;
}

test("a later server's clashing port moves to its slot default", () => {
  const servers = [server("s1", { apns_mock: 18378 }), server("s2", { apns_mock: 18378 }, 1)];
  assert.deepEqual(portConflictFixes(servers), [{ serverId: "s2", field: "apns_mock", to: 8388 }]);
});

test("a taken default steps up to a number no server uses", () => {
  const servers = [server("s1", { apns_mock: 8388 }), server("s2", { apns_mock: 8388, redis: 8090 }, 1)];
  assert.deepEqual(portConflictFixes(servers), [
    { serverId: "s2", field: "redis", to: 6389 },
    { serverId: "s2", field: "apns_mock", to: 8389 },
  ]);
});

test("applying the fixes leaves every port distinct", () => {
  const servers = [server("s1", {}), server("s2", { apns_mock: 8080 }, 1), server("s3", { apns_mock: 8080 }, 2)];
  const fixes = portConflictFixes(servers);
  assert.equal(fixes.length, 2);
  const after = applyPortMoves({ servers } as Settings, fixes).servers.flatMap((s) => Object.values(s.ports));
  assert.equal(new Set(after).size, after.length);
  assert.equal(servers[1].ports.apns_mock, 8080);
});

test("a reserved server keeps its port and the other one moves", () => {
  const servers = [server("s1", { server: 8090 }), server("s2", {}, 1)];
  assert.deepEqual(portConflictFixes(servers), [{ serverId: "s2", field: "server", to: 8091 }]);
  assert.deepEqual(portConflictFixes(servers, new Set(["s2"])), [{ serverId: "s1", field: "server", to: 8080 }]);
});

test("no conflicts, no moves", () => {
  assert.deepEqual(portConflictFixes([server("s1", {}), server("s2", {}, 1)]), []);
});
