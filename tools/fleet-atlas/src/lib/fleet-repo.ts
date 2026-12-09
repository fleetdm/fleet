import { existsSync, promises as fs } from "node:fs";
import path from "node:path";
import { FLEET_REPO_PATH as CONFIG_FLEET_REPO_PATH } from "./config";

// Resolve the Fleet repo root for server-side file reads, with the same
// precedence the Python audit script uses so behavior stays consistent:
//   1. $FLEET_REPO_PATH (legacy server-only env var).
//   2. $NEXT_PUBLIC_FLEET_REPO_PATH (also used for client-side editor links).
//   3. Walk up from this file. When Atlas lives at
//      fleet/tools/fleet-atlas/src/lib/, the Fleet root is five parents up
//      and has cmd/fleet + server/fleet as children.
//   4. Fall back to process.cwd(); if that doesn't look like Fleet either,
//      every read throws a clear error instead of silently ENOENTing.
//
// Resolved once at module load (server-side only).
function resolveRepoPath(): string {
  const envOverride =
    process.env.FLEET_REPO_PATH ||
    process.env.NEXT_PUBLIC_FLEET_REPO_PATH ||
    CONFIG_FLEET_REPO_PATH;
  if (envOverride) return path.resolve(envOverride);

  const looksLikeFleet = (p: string) =>
    existsSync(path.join(p, "cmd", "fleet")) &&
    existsSync(path.join(p, "server", "fleet"));

  // __dirname isn't available in ESM, but this file is bundled server-side
  // by Next so we can use import.meta.url.
  const here = path.dirname(new URL(import.meta.url).pathname);
  const candidate = path.resolve(here, "..", "..", "..", "..", "..");
  if (looksLikeFleet(candidate)) return candidate;

  const cwd = process.cwd();
  if (looksLikeFleet(cwd)) return cwd;
  if (looksLikeFleet(path.join(cwd, "..", ".."))) {
    return path.resolve(cwd, "..", "..");
  }

  return "";
}

const RESOLVED_REPO_PATH = resolveRepoPath();

function resolveSafe(relPath: string): string {
  if (!RESOLVED_REPO_PATH) {
    throw new Error(
      "Fleet repo path is not resolved. Set NEXT_PUBLIC_FLEET_REPO_PATH, " +
        "run Atlas from inside fleetdm/fleet/tools/fleet-atlas/, or set " +
        "FLEET_REPO_PATH explicitly.",
    );
  }
  const abs = path.resolve(RESOLVED_REPO_PATH, relPath);
  if (!abs.startsWith(path.resolve(RESOLVED_REPO_PATH) + path.sep)) {
    throw new Error(`refusing to read outside Fleet repo: ${relPath}`);
  }
  return abs;
}

export async function readFleetFile(relPath: string): Promise<string> {
  return fs.readFile(resolveSafe(relPath), "utf8");
}

export async function readFleetLines(
  relPath: string,
  start: number,
  end: number,
): Promise<{ content: string; startLine: number }> {
  const full = await readFleetFile(relPath);
  const lines = full.split("\n");
  const s = Math.max(1, start);
  const e = Math.min(lines.length, end);
  return { content: lines.slice(s - 1, e).join("\n"), startLine: s };
}

export async function fleetFileExists(relPath: string): Promise<boolean> {
  if (!RESOLVED_REPO_PATH) return false;
  try {
    await fs.access(resolveSafe(relPath));
    return true;
  } catch {
    return false;
  }
}

export async function listFleetDir(relPath: string): Promise<string[]> {
  return fs.readdir(resolveSafe(relPath));
}
