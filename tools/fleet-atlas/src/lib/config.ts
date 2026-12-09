// Optional. Set NEXT_PUBLIC_FLEET_REPO_PATH (absolute path to a local
// fleetdm/fleet checkout) to turn file citations into clickable editor links.
// Unset in hosted deploys, in which case editorLink() returns a plain GitHub
// link instead.
//
// The NEXT_PUBLIC_ prefix is deliberate: this value needs to resolve to the
// same string during server render and client render (otherwise citation URLs
// mismatch at hydration). NEXT_PUBLIC_ is Next.js's mechanism for inlining a
// value into the client bundle. In production / CI, nobody sets it, so links
// uniformly default to github.com/fleetdm/fleet.
export const FLEET_REPO_PATH = process.env.NEXT_PUBLIC_FLEET_REPO_PATH ?? "";

export const EDITOR_URL_SCHEME =
  process.env.NEXT_PUBLIC_EDITOR_URL_SCHEME ?? "vscode://file";

const FLEET_GITHUB_BLOB = "https://github.com/fleetdm/fleet/blob/main";

export function editorLink(relPath: string, line?: number) {
  if (!FLEET_REPO_PATH) {
    return line
      ? `${FLEET_GITHUB_BLOB}/${relPath}#L${line}`
      : `${FLEET_GITHUB_BLOB}/${relPath}`;
  }
  const abs = `${FLEET_REPO_PATH}/${relPath}`;
  return line ? `${EDITOR_URL_SCHEME}/${abs}:${line}` : `${EDITOR_URL_SCHEME}/${abs}`;
}
