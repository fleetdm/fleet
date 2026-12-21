// Multi-server helpers. A "server" is one independent local Fleet instance:
// its own git worktree (so it can build/run a different branch), host ports,
// docker compose project, and serve config. Server 1 keeps the canonical dev
// ports so it behaves byte-identically to the single-server era; additional
// servers get offset ports + a scoped docker stack.
import type { ProcInfo, ServerProfile, ServerPorts, Settings } from "./ipc";

export const MAX_SERVERS = 3;

// --- identity / lookup ---

export function activeServer(settings: Settings): ServerProfile {
  return (
    settings.servers.find((s) => s.id === settings.active_server_id) ??
    settings.servers[0]
  );
}

export function serverById(
  settings: Settings,
  id: string,
): ServerProfile | undefined {
  return settings.servers.find((s) => s.id === id);
}

/// Returns new Settings with server `id` replaced by updater(server). Spreads
/// the rest so legacy/unrelated fields are preserved.
export function updateServer(
  settings: Settings,
  id: string,
  updater: (s: ServerProfile) => ServerProfile,
): Settings {
  return {
    ...settings,
    servers: settings.servers.map((s) => (s.id === id ? updater(s) : s)),
  };
}

export function updateActiveServer(
  settings: Settings,
  updater: (s: ServerProfile) => ServerProfile,
): Settings {
  return updateServer(settings, settings.active_server_id, updater);
}

export function canAddServer(settings: Settings): boolean {
  return settings.servers.length < MAX_SERVERS;
}

// --- ports ---

export const PORT_FIELDS: { key: keyof ServerPorts; label: string }[] = [
  { key: "server", label: "fleet serve" },
  { key: "mysql", label: "MySQL" },
  { key: "redis", label: "Redis" },
  { key: "s3", label: "S3" },
  { key: "s3_console", label: "S3 console" },
  { key: "apns_mock", label: "Mock APNs" },
];

/// Mirrors settings.DefaultPortsForIndex in Go.
export function defaultPortsForIndex(i: number): ServerPorts {
  return {
    server: 8080 + i * 10,
    mysql: 3306 + i * 20,
    redis: 6379 + i * 10,
    s3: 9000 + i * 20,
    s3_console: 9001 + i * 10,
    apns_mock: 8378 + i * 10,
  };
}

export type PortMove = {
  serverId: string;
  field: keyof ServerPorts;
  to: number;
};

/// Resolves each port claimed more than once: the first claim keeps it, and
/// each later one moves to its server's default port for that field, or the
/// next number up that no server is configured with. Servers in `fixed`
/// (reserved by an agent, so saving restores their ports) claim first and
/// never move.
export function portConflictFixes(servers: ServerProfile[], fixed: ReadonlySet<string> = new Set()): PortMove[] {
  const taken = new Set<number>();
  for (const s of servers) for (const f of PORT_FIELDS) taken.add(s.ports[f.key]);
  const claimed = new Set<number>();
  for (const s of servers) if (fixed.has(s.id)) for (const f of PORT_FIELDS) claimed.add(s.ports[f.key]);
  const moves: PortMove[] = [];
  servers.forEach((s, i) => {
    if (fixed.has(s.id)) return;
    for (const { key } of PORT_FIELDS) {
      const port = s.ports[key];
      if (!claimed.has(port)) {
        claimed.add(port);
        continue;
      }
      let to = defaultPortsForIndex(i)[key];
      while (taken.has(to)) to++;
      taken.add(to);
      claimed.add(to);
      moves.push({ serverId: s.id, field: key, to });
    }
  });
  return moves;
}

export function applyPortMoves(settings: Settings, moves: PortMove[]): Settings {
  return {
    ...settings,
    servers: settings.servers.map((s) => {
      const mine = moves.filter((m) => m.serverId === s.id);
      if (mine.length === 0) return s;
      const ports = { ...s.ports };
      for (const m of mine) ports[m.field] = m.to;
      return { ...s, ports };
    }),
  };
}

// --- process / log namespacing ---
//
// Per-server processes are keyed `<serverID>:<base>` so two servers' chains
// never collide in the process manager. ngrok / python stay global (one each).

export function procId(serverId: string, base: string): string {
  return `${serverId}:${base}`;
}

/// The fleet-serve log channel for a server (one structured-log ring + on-disk
/// file per server).
export function serveChannel(serverId: string): string {
  return `fleet-serve-${serverId}`;
}

// --- docker compose ---

/// The docker network the compose project creates (`<project>_default`). Used
/// by backup.sh / restore.sh, which attach a one-off mysql client container to
/// it via FLEET_COMPOSE_NETWORK.
export function composeNetwork(server: ServerProfile): string {
  return `${server.compose_project}_default`;
}

// One-off client image for db backup/restore. Matches tools/backup_db/*.sh
// (${FLEET_MYSQL_IMAGE:-mysql:8.0.44}).
const DB_CLIENT_IMAGE = "mysql:8.0.44";

/// `bash -c` payload that dumps a server's `fleet` DB, via that server's compose
/// network, to a gzipped file. Hangar builds this itself instead of shelling out
/// to the worktree's tools/backup_db/backup.sh, because secondary worktrees run
/// old/released refs whose scripts predate FLEET_COMPOSE_NETWORK and would
/// silently target the primary (fleet_default) stack. `set -o pipefail` inside
/// the container makes a failed mysqldump fail the whole command instead of
/// writing a "successful" empty archive.
export function dbBackupCommand(server: ServerProfile, absPath: string): string {
  const net = composeNetwork(server);
  return (
    `docker run --rm --network '${net}' ${DB_CLIENT_IMAGE} ` +
    `bash -c 'set -o pipefail; mysqldump -hmysql -uroot -ptoor ` +
    `--default-character-set=utf8mb4 --add-drop-database --databases fleet | gzip -' ` +
    `> '${absPath}'`
  );
}

/// `bash -c` payload that restores a gzipped dump into a server's `fleet` DB via
/// that server's compose network. See dbBackupCommand for why Hangar owns this.
export function dbRestoreCommand(
  server: ServerProfile,
  absPath: string,
): string {
  const net = composeNetwork(server);
  return (
    `docker run --rm -i --network '${net}' ${DB_CLIENT_IMAGE} ` +
    `bash -c 'set -o pipefail; gzip -dc - | MYSQL_PWD=toor mysql -hmysql -uroot fleet' ` +
    `< '${absPath}'`
  );
}

/// docker compose env that maps the parameterized host ports to this server's
/// block. Read by the `${FLEET_*_PORT:-default}` substitutions in
/// docker-compose.yml at `up` time.
export function dockerEnvFor(server: ServerProfile): Array<[string, string]> {
  const p = server.ports;
  return [
    ["FLEET_MYSQL_PORT", String(p.mysql)],
    ["FLEET_REDIS_PORT", String(p.redis)],
    ["FLEET_S3_PORT", String(p.s3)],
    ["FLEET_S3_CONSOLE_PORT", String(p.s3_console)],
  ];
}

/// `docker compose -p <project> up -d [services...]`. The default stack (server
/// 1) brings up everything, matching prior single-server behavior; secondary
/// stacks bring up only what a parallel fleet server needs (mysql/redis/s3),
/// so the optional services (mail, saml, prometheus, …) don't collide on their
/// host ports between projects.
export function dockerUpArgs(server: ServerProfile): string[] {
  const args = ["compose", "-p", server.compose_project, "up", "-d"];
  if (!isDefaultStack(server)) {
    args.push("mysql", "redis", "s3");
  }
  return args;
}

// --- fleet serve / prepare db ---

/// True when the server is on the canonical dev ports. For the default stack we
/// omit the address flags / S3 env so `fleet serve --dev` runs exactly as it
/// did pre-multi-server; non-default stacks get explicit addresses.
export function isDefaultStack(server: ServerProfile): boolean {
  const p = server.ports;
  return (
    p.server === 8080 && p.mysql === 3306 && p.redis === 6379 && p.s3 === 9000
  );
}

export function serveArgsFor(server: ServerProfile): string[] {
  const cfg = server.fleet_serve;
  const args = ["serve", "--dev"];
  const configPath = cfg.config_path?.trim();
  if (configPath) args.push("--config", configPath);
  if (cfg.premium) args.push("--dev_license");
  if (cfg.debug) args.push("--debug");
  if (cfg.logging_debug) args.push("--logging_debug");
  if (!isDefaultStack(server)) {
    const p = server.ports;
    args.push("--server_address", `localhost:${p.server}`);
    args.push("--mysql_address", `localhost:${p.mysql}`);
    args.push("--redis_address", `localhost:${p.redis}`);
  }
  return args;
}

/// fleet-serve env as [key, value] tuples. The user's configured env comes
/// first (enabled, non-empty-key rows only); non-default stacks then get the
/// S3 endpoint overrides so the server talks to its own object store.
/// mockUrl is this server's running mock APNs (apnsMockLiveUrl), which Fleet
/// then pushes to instead of Apple; null when it isn't running.
export function serveEnvFor(
  server: ServerProfile,
  mockUrl: string | null = null,
): Array<[string, string]> {
  const rows: Array<[string, string]> = server.fleet_serve.env
    .map((e) => ({ ...e, key: e.key.trim() }))
    .filter((e) => e.enabled && e.key.length > 0)
    .map((e) => [e.key, e.value] as [string, string]);
  // A push URL the user set by hand wins over the mock's, even an empty one.
  if (mockUrl && userEnvValue(server, APNS_PUSH_URL_ENV) === undefined) {
    rows.push([APNS_PUSH_URL_ENV, mockUrl]);
  }
  if (!isDefaultStack(server)) {
    const s3 = `http://localhost:${server.ports.s3}`;
    rows.push(["FLEET_S3_SOFTWARE_INSTALLERS_ENDPOINT_URL", s3]);
    rows.push(["FLEET_S3_CARVES_ENDPOINT_URL", s3]);
  }
  return rows;
}

/// `fleet prepare db --dev`, pointed at the server's MySQL for non-default
/// stacks (dev uses root/toor to create the schema).
export function prepareDbArgsFor(server: ServerProfile): string[] {
  const args = ["prepare", "db", "--dev"];
  if (!isDefaultStack(server)) {
    args.push(`--mysql_address=localhost:${server.ports.mysql}`);
    args.push(
      "--mysql_username=root",
      "--mysql_password=toor",
      "--mysql_database=fleet",
    );
  }
  return args;
}

/// Label for the fleet-serve row/chip: reflects premium/free (the flag that
/// meaningfully changes server behavior).
export function serveLabelFor(server: ServerProfile): string {
  return server.fleet_serve.premium
    ? "fleet serve --dev (premium)"
    : "fleet serve --dev (free)";
}

// --- mock APNs ---
//
// cmd/apple-apns-mock stands in for Apple's push service so osquery-perf's
// simulated Apple devices get MDM pushes. Each server runs its own, on its own
// Redis, started on demand from the osquery-perf tab. Fleet sends every Apple
// push to one URL, so while fleet serve pushes to the mock, real Apple devices
// on that server get none. It reads the URL only at startup, with --dev.

export const APNS_PUSH_URL_ENV = "FLEET_DEV_MDM_APPLE_PUSH_SERVER_URL";
/// Swaps Fleet's pusher for a no-op, so pushes never reach the mock either.
export const APNS_DISABLE_PUSH_ENV = "FLEET_DEV_MDM_APPLE_DISABLE_PUSH";

/// 127.0.0.1, not localhost: the mock listens on IPv4 only. Matches
/// apnsmock.URL on the Go side.
export function apnsMockUrl(
  server: ServerProfile,
  port = server.ports.apns_mock,
): string {
  return `http://127.0.0.1:${port}`;
}

export function apnsMockProcId(server: ServerProfile): string {
  return procId(server.id, "apns-mock");
}

export function apnsMockChannel(serverId: string): string {
  return `apns-mock-${serverId}`;
}

/// ProcInfo.meta key holding the push URL fleet serve was started with ("" for
/// none), so a serve that no longer matches the mock's state is noticed.
export const SERVE_PUSH_URL_META = "apns_push_url";

/// The push URL fleet serve gets from serveEnvFor, or undefined for Apple's.
export function servePushUrlFor(
  server: ServerProfile,
  mockUrl: string | null,
): string | undefined {
  return serveEnvFor(server, mockUrl)
    .filter(([k]) => k === APNS_PUSH_URL_ENV)
    .pop()?.[1];
}

/// Start metadata for fleet serve; every path that starts it passes this.
export function serveMetaFor(
  server: ServerProfile,
  mockUrl: string | null,
): Record<string, string> {
  return { [SERVE_PUSH_URL_META]: servePushUrlFor(server, mockUrl) ?? "" };
}

/// The value of an enabled serve env row the user added, or undefined.
export function userEnvValue(
  server: ServerProfile,
  key: string,
): string | undefined {
  // The last enabled row wins, as it does in the env fleet serve starts with.
  return server.fleet_serve.env
    .filter((e) => e.enabled && e.key.trim() === key)
    .pop()?.value;
}

/// Why this server's Fleet won't push to its mock at mockUrl, or null when
/// nothing in its env gets in the way.
export function apnsMockEnvConflict(
  server: ServerProfile,
  mockUrl = apnsMockUrl(server),
): string | null {
  const disable = userEnvValue(server, APNS_DISABLE_PUSH_ENV);
  if (disable === "1") {
    return `${APNS_DISABLE_PUSH_ENV}=1 is set in this server's env, so Fleet sends no pushes at all. Turn that row off.`;
  }
  const url = userEnvValue(server, APNS_PUSH_URL_ENV);
  if (url !== undefined && url.trim() !== mockUrl) {
    return `${APNS_PUSH_URL_ENV} is set to ${url.trim() || "an empty value"} in this server's env, which overrides the mock's ${mockUrl}.`;
  }
  return null;
}

/// True when the running serve process pushes somewhere else than it would if
/// started now (to the running mock at mockUrl, else Apple), so it needs a
/// restart.
export function serveNeedsRestartForApns(
  server: ServerProfile,
  serveProc: ProcInfo,
  mockUrl: string | null,
): boolean {
  const want = servePushUrlFor(server, mockUrl) ?? "";
  const started = serveProc.meta?.[SERVE_PUSH_URL_META];
  // A serve started before Hangar recorded its push URL (or adopted after a
  // Hangar restart) only tells whether it had one.
  if (started === undefined) {
    return (serveProc.env_keys ?? []).includes(APNS_PUSH_URL_ENV) !== (want !== "");
  }
  return started !== want;
}

/// The port this server's running mock listens on, read from its command line,
/// or undefined when Hangar isn't running one. It keeps that port when the one
/// in Settings changes; that applies at its next start.
export function apnsMockRunningPort(
  server: ServerProfile,
  procs: ProcInfo[],
): number | undefined {
  const proc = procs.find(
    (p) =>
      p.id === apnsMockProcId(server) &&
      (p.state === "running" || p.state === "stopping"),
  );
  const port = proc && /--listen \S+:(\d+)/.exec(proc.command)?.[1];
  return port ? Number(port) : undefined;
}

/// The URL of this server's running mock APNs, or null when it isn't running.
/// fleet serve and osquery-perf use it, wherever the mock actually listens.
export function apnsMockLiveUrl(server: ServerProfile, procs: ProcInfo[]): string | null {
  const port = apnsMockRunningPort(server, procs);
  return port === undefined ? null : apnsMockUrl(server, port);
}

/// `go run ./cmd/apple-apns-mock` from the primary repo, like Hangar's other
/// repo tools (SCEP, TUF, MDM assets): the mock is independent of the Fleet
/// version a server runs, and an older worktree may predate it.
export function apnsMockStartArgs(
  server: ServerProfile,
  settings: Settings,
): {
  id: string;
  label: string;
  cwd: string;
  program: string;
  args: string[];
  log_channel: string;
} | null {
  const cwd = settings.servers[0]?.worktree_path;
  if (!cwd) return null;
  return {
    id: apnsMockProcId(server),
    label: "mock APNs",
    cwd,
    program: "go",
    args: [
      "run",
      "./cmd/apple-apns-mock",
      "--listen",
      `127.0.0.1:${server.ports.apns_mock}`,
      "--redis-address",
      `127.0.0.1:${server.ports.redis}`,
    ],
    log_channel: apnsMockChannel(server.id),
  };
}

/// The Hangar server a URL points at (a local address on one of its serve
/// ports), or undefined for anything else, e.g. a remote or load-test server.
export function serverForUrl(
  settings: Settings,
  url: string,
): ServerProfile | undefined {
  let parsed: URL;
  try {
    parsed = new URL(url.trim());
  } catch {
    return undefined;
  }
  if (!["localhost", "127.0.0.1", "[::1]"].includes(parsed.hostname)) {
    return undefined;
  }
  const port = Number(
    parsed.port || (parsed.protocol === "https:" ? 443 : 80),
  );
  return settings.servers.find((s) => s.ports.server === port);
}

// --- presentation ---

/// Server accent key → CSS variable. Used by the switcher, status dots, and
/// per-server chrome so each server reads as a distinct color.
export function serverColorVar(color: string): string {
  switch (color) {
    case "purple":
      return "var(--core-fleet-purple)";
    case "blue":
      return "var(--core-vibrant-blue)";
    case "green":
    default:
      return "var(--core-fleet-green)";
  }
}

export type { ServerProfile, ServerPorts };
