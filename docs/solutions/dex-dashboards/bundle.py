#!/usr/bin/env python3
"""Package the dashboard code into one file for the routine.

  bundle.py --out DIR [--artifact URL]

Writes:
  DIR/dex-dashboards.json   publish on the artifact as src/dex-dashboards.json
  DIR/placeholder.html      the artifact's first version, shown until the routine's first run
and prints the bundle's sha256, which goes in the routine prompt. The routine
refuses to run a bundle whose hash doesn't match.

With --artifact (the combined artifact's URL), also writes DIR/moved-<page>.html for each
page of a setup from before the pages were combined: publish each on that page's old
artifact so its link points to the same page in the new one.
"""
import argparse
import hashlib
import html
import json
import os
import re

HERE = os.path.dirname(os.path.abspath(__file__))
FILES = [
    "run.py", "collect.py", "vendor.py", "build.py",
    "templates/base.css", "templates/base.js",
    "templates/lifecycle.html", "templates/software.html", "templates/patch.html", "templates/ai.html",
    "templates/connectivity.html", "templates/analytics.html", "templates/sustainability.html",
    "templates/policies.html", "templates/experience.html", "templates/overview.html",
]
# Each page's old artifact link opens it in the combined artifact with "#<page>".
TITLES = {"lifecycle": "Hardware lifecycle", "software": "Software usage", "patch": "Patch velocity", "ai": "AI governance",
          "connectivity": "Connectivity", "analytics": "Analytics", "sustainability": "Sustainability", "policies": "Policies",
          "experience": "Experience score", "overview": "Overview"}
PLACEHOLDER = """<title>{title}</title>
<meta name="claude:viewport-fit-sides" content="cover">
<style>
:root {{ --bg: #f4f5f8; --ink: #192147; --muted: #6b7090; }}
@media (prefers-color-scheme: dark) {{ :root:not([data-theme="light"]) {{ --bg: #181a1f; --ink: #e2e4ea; --muted: #8f93a6; color-scheme: dark; }} }}
:root[data-theme="dark"] {{ --bg: #181a1f; --ink: #e2e4ea; --muted: #8f93a6; color-scheme: dark; }}
body {{ background: var(--bg); color: var(--ink); font: 15px/1.5 system-ui, -apple-system, "Segoe UI", sans-serif; }}
main {{ max-width: 640px; margin: 0 auto; padding-block: 64px; padding-left: max(16px, env(safe-area-inset-left, 0px)); padding-right: max(16px, env(safe-area-inset-right, 0px)); }}
p {{ color: var(--muted); }}
</style>
<main>
  <h1>{title}</h1>
  <p>{body}</p>
</main>
"""
WAITING = "These dashboards fill in after the routine's first run. Each run rebuilds them from your Fleet data."
MOVED = ('This dashboard is now part of <a href="{url}#{page}" target="_top">{name}</a>, '
         "with its history and settings. Update your bookmark.")


def bundle_hash(files):
    return hashlib.sha256(json.dumps(files, sort_keys=True, separators=(",", ":")).encode()).hexdigest()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", required=True)
    ap.add_argument("--artifact", help="the combined artifact's URL, for the moved-<page>.html pages")
    args = ap.parse_args()
    os.makedirs(args.out, exist_ok=True)
    files = {}
    for rel in FILES:
        with open(os.path.join(HERE, rel)) as f:
            files[rel] = f.read()
    with open(os.path.join(args.out, "dex-dashboards.json"), "w") as f:
        json.dump({"name": "dex-dashboards", "files": files}, f)
    name = html.escape(os.environ.get("DEX_TITLE") or "DEX dashboards")
    with open(os.path.join(args.out, "placeholder.html"), "w") as f:
        f.write(PLACEHOLDER.format(title=name, body=WAITING))
    if args.artifact:
        if not re.fullmatch(r"https://claude\.ai/[A-Za-z0-9/_-]+", args.artifact):
            raise SystemExit("--artifact must be the artifact's claude.ai link")
        for page, title in TITLES.items():
            with open(os.path.join(args.out, f"moved-{page}.html"), "w") as f:
                f.write(PLACEHOLDER.format(title=title, body=MOVED.format(url=args.artifact, page=page, name=name)))
    print(bundle_hash(files))


if __name__ == "__main__":
    main()
