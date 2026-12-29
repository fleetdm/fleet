#!/usr/bin/env python3
"""One run: collect a Fleet snapshot and the vendors' latest releases, then rebuild every page.

  run.py --work DIR --in DIR [--first-run] [--artifact URL] [--site DIR] [--scoring FILE]

All ten pages are one artifact: the overview is its main page (index.html), and each
dashboard is a page in its own folder (<page>/index.html), with its data and history
files under <page>/data/. Pages link to each other by relative path.

--in holds each page's last history: IN/<page>/history.gz.txt, plus any part
files it lists, or a copy of the last run's WORK/out. A history from before the files
were compressed (history.json) still loads, and this run replaces it. Writes the
artifact's files under WORK/out, then prints one or more lines:

  PUBLISH {"batch": "1/2", "url": ..., "file_path": ..., "files": {...}}

Each is one Artifact publish call, file removals included. One publish carries at
most 64 MB, so a large fleet's pages are split across several. A page's history can
go in an earlier batch than the page, but the page and its data parts always go
together, with a list of their files and sizes (data/history-page.txt, read back with
the histories), and so do a history's parts. Pages that shrink publish first, so no
batch leaves the artifact over its version limit. --artifact is the artifact's URL.
--site also writes a static copy of every page, without histories, for hosting on
your own domain.

The experience score uses scoring settings from --scoring, else IN/experience/scoring.json
(the settings saved on the Experience page, which the routine reads first), else
DEX_SCORING_FILE, else Fleet's defaults. The page itself always uses the settings saved on
it; these only set the overview's card and the page's starting point.

A large fleet can take longer than one 10-minute command. When the time budget
runs out, run.py saves what it collected under WORK and prints CONTINUE; run
the same command again to pick up where it stopped. Exits non-zero without
writing pages when the data looks wrong, so nothing bad is published.
"""
import argparse
import datetime as dt
import json
import os
import shutil
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import build  # noqa: E402
import collect  # noqa: E402
import vendor  # noqa: E402

# Experience comes last: it scores computers from the other pages' data.
PAGES = ("lifecycle", "software", "patch", "ai", "connectivity", "analytics", "sustainability", "policies", "experience")
# Pages whose history can start over without harm, so a setup that adds one later keeps
# running: Experience only keeps the signals it scores, which it rebuilds from tomorrow on.
FRESH_OK = {"experience"}
# Room left in the time budget for building and writing pages.
BUILD_RESERVE = 150
# One Artifact publish carries at most 64 MB and 255 files, and one version holds at most
# 256 MB and 511 files. These stay under those with room for request overhead and the
# files the routine doesn't publish: the source bundle and the scoring settings.
PUBLISH_LIMIT = 60_000_000
PUBLISH_FILES = 250
VERSION_LIMIT = 240_000_000
VERSION_FILES = 500
# A saved snapshot older than this is from an earlier run, not a resumed one.
RESUME_HOURS = 6
# A first run whose publish stopped partway left only some pages' histories. The next run
# finishes it when every history it finds began within this many days.
FIRST_RUN_DAYS = 3
# The page's published files and their sizes, published with the page so it always
# matches it. Named like a history so the routine reads it back and --site leaves it out.
PAGE_MANIFEST = "data/history-page.txt"


def check_size(page, paths):
    for p in paths:
        size = os.path.getsize(p)
        if size > build.FILE_LIMIT:
            sys.exit(f"FATAL: {page} wrote {os.path.basename(p)} at {size} bytes, over the 16 MB artifact file limit.")


def check_conversion(page, hist, work):
    """Before a history is replaced by one in the other format (compressed, or plain JSON
    with DEX_HISTORY_FORMAT=json), check the new copy reads back to exactly the same
    data, so converting never loses any."""
    tmp = os.path.join(work, "conversion-check", page)
    shutil.rmtree(tmp, ignore_errors=True)
    build.save_history(hist, tmp, [])
    again = build.load_history(os.path.join(tmp, "history" + build.HISTORY_SUFFIX))[0]
    if build.history_digest(again) != build.history_digest(hist):
        sys.exit(f"FATAL: {page}'s history didn't read back the same after compressing. Not replacing it.")
    shutil.rmtree(tmp, ignore_errors=True)
    print(f"{page}: converted history checks out ({build.history_digest(hist)[:12]}).")


def mb(n):
    return f"{n / 1_000_000:g} MB"


def batches(main_page, groups, artifact=True):
    """Pack the file groups into publish calls under the size and file limits, never
    splitting a group. Each page has two, in this order: its history, then the page with
    its data parts, so a page always matches its data and a history's parts always match
    each other, even when a later batch fails. A group is {"files", "old_bytes",
    "old_count"}: what it replaces on the artifact, with old_bytes None when unknown
    (taken as unchanged). Pages that shrink go first, and every state between calls is
    checked against the version limit. Without an artifact (a site on your own host),
    nothing is published, so no limit applies and every file goes in one list."""
    def size(files):
        return sum(os.path.getsize(f["from"]) for f in files.values() if f)

    def count(files):
        return sum(1 for f in files.values() if f)

    def name(g):
        return next(iter(g["files"])).split("/")[0]

    if not artifact:
        # A site on your own host is copied, not published, so no publish limits apply.
        return [{k: v for g in groups for k, v in g["files"].items()}]
    main_size = os.path.getsize(main_page)
    total = main_size + sum(size(g["files"]) for g in groups)
    n_files = 1 + sum(count(g["files"]) for g in groups)
    if total > VERSION_LIMIT or n_files > VERSION_FILES:
        sys.exit(f"FATAL: the pages are {total} bytes in {n_files} files, over what one artifact version holds "
                 f"({mb(VERSION_LIMIT)}, {VERSION_FILES} files). Shorten the histories or move to a self-hosted site.")
    for g in groups:
        what = "history" if g["kind"] == "history" else "page and its data"
        if main_size + size(g["files"]) > PUBLISH_LIMIT:
            sys.exit(f"FATAL: {name(g)}'s {what} is {size(g['files'])} bytes, over what one publish carries ({mb(PUBLISH_LIMIT)}).")
        if 1 + len(g["files"]) > PUBLISH_FILES:
            sys.exit(f"FATAL: {name(g)}'s {what} adds or removes {len(g['files'])} files, over what one publish "
                     f"carries ({PUBLISH_FILES}).")

    def old_size(g):
        return size(g["files"]) if g["old_bytes"] is None else g["old_bytes"]
    pairs = [groups[i:i + 2] for i in range(0, len(groups), 2)]
    pairs.sort(key=lambda pair: sum(size(g["files"]) - old_size(g) for g in pair))
    calls, cur, cur_size, cur_count = [], [], main_size, 1
    for g in (g for pair in pairs for g in pair):
        g_size, g_count = size(g["files"]), len(g["files"])
        if cur and (cur_size + g_size > PUBLISH_LIMIT or cur_count + g_count > PUBLISH_FILES):
            calls.append(cur)
            cur, cur_size, cur_count = [], main_size, 1
        cur.append(g)
        cur_size += g_size
        cur_count += g_count
    calls.append(cur)

    state = main_size + sum(old_size(g) for g in groups)
    state_files = 1 + sum(g["old_count"] for g in groups)
    for i, call in enumerate(calls[:-1], 1):
        state += sum(size(g["files"]) - old_size(g) for g in call)
        state_files += sum(count(g["files"]) - g["old_count"] for g in call)
        if state > VERSION_LIMIT or state_files > VERSION_FILES:
            sys.exit(f"FATAL: after batch {i} of {len(calls)}, the artifact would hold {state} bytes in "
                     f"{state_files} files, over what one version holds ({mb(VERSION_LIMIT)}, {VERSION_FILES} files). "
                     "Shorten the histories or move to a self-hosted site.")
    return [{k: v for g in call for k, v in g["files"].items()} for call in calls]


def scoring_settings(args):
    """(settings, where they came from) for the experience score."""
    saved = os.path.join(args.indir, "experience", "scoring.json") if args.indir else None
    for path, source in ((args.scoring, "file"), (saved, "page"), (build.SCORING_FILE, "file")):
        settings = build.load_scoring(path)
        if settings is not None:
            print(f"Experience scoring settings from {path}.")
            return settings, source
    return None, "built-in"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--work", required=True)
    ap.add_argument("--in", dest="indir", help="IN/<page>/ holds each page's history; leave out with --first-run")
    ap.add_argument("--first-run", action="store_true", help="allow missing history (starts a new baseline)")
    ap.add_argument("--artifact", help="the artifact's URL, for the publish calls")
    ap.add_argument("--site", help="also write a static copy of the pages here, for your own web host")
    ap.add_argument("--budget", type=int, default=540, help="seconds before saving progress and printing CONTINUE")
    ap.add_argument("--scoring", help="a JSON file of experience scoring settings")
    args = ap.parse_args()
    args.work = os.path.abspath(args.work)
    started = time.monotonic()

    hist, manifests, old_hist_bytes, missing = {}, {}, {}, []
    for page in PAGES:
        # A previous run's out folder keeps each page's files under data/.
        p = args.indir and (build.find_history(os.path.join(args.indir, page))
                            or build.find_history(os.path.join(args.indir, page, "data")))
        if not p and page not in FRESH_OK:
            missing.append(page)
        hist[page] = build.load_history(p) if p else ({}, [], [])
        if p and not p.endswith(build.HISTORY_SUFFIX):
            check_conversion(page, hist[page][0], args.work)
        folder = os.path.dirname(p) if p else None
        old_hist_bytes[page] = sum(os.path.getsize(os.path.join(folder, os.path.basename(n))) for n in hist[page][1])
        manifest = folder and os.path.join(folder, os.path.basename(PAGE_MANIFEST))
        manifests[page] = None
        if manifest and os.path.exists(manifest):
            with open(manifest) as f:
                manifests[page] = json.load(f)["files"]
    if missing and not args.first_run:
        today = dt.datetime.now(dt.timezone.utc).date()
        began = [hist[page][0].get("since") for page in PAGES if hist[page][1]]
        if not began or not all(s and (today - dt.date.fromisoformat(s)).days <= FIRST_RUN_DAYS for s in began):
            sys.exit(f"FATAL: history for {', '.join(missing)} is missing from {args.indir}. Re-read it from the "
                     "artifact; pass --first-run only when starting over.")
        print(f"Finishing the first run, whose publish stopped partway: starting history for {', '.join(missing)}.")

    os.makedirs(args.work, exist_ok=True)
    snap_path = os.path.join(args.work, "snapshot.json")
    snap = None
    if os.path.exists(snap_path):
        with open(snap_path) as f:
            saved = json.load(f)
        age = dt.datetime.now(dt.timezone.utc) - build.parse_ts(saved["generated_at"])
        if age < dt.timedelta(hours=RESUME_HOURS):
            snap = saved
            print(f"Using the snapshot collected at {saved['generated_at']}.")
    if snap is None:
        checkpoint = os.path.join(args.work, "collect")
        # Hardware lifecycle's history keeps the Get host fields between runs; see collect.py.
        snap = collect.collect(collect.from_env(), keep=build.keep_software_row, checkpoint=checkpoint,
                               deadline=started + args.budget - BUILD_RESERVE,
                               detail_cache=hist["lifecycle"][0].get("detail_cache"))
        if snap is None:
            pages = len(os.listdir(os.path.join(checkpoint, "pages")))
            print(f"CONTINUE: collected {pages} pages of hosts so far and saved them under {args.work}. "
                  "Run the same command again to finish.")
            sys.exit(3)
        snap["vendor"] = vendor.fetch()
        collect.write_json(snap_path, snap)
        print(collect.summary(snap))
        print(vendor.summary(snap["vendor"]))
        if time.monotonic() > started + args.budget - BUILD_RESERVE:
            print("CONTINUE: collection finished and is saved. Run the same command again to build the pages.")
            sys.exit(3)

    computers = sum(1 for h in snap["hosts"] if h["platform"] and h["platform"] not in collect.NOT_COMPUTERS)
    if computers == 0:
        sys.exit("FATAL: Fleet returned no macOS, Windows, or Linux hosts. Not rebuilding.")
    if "detail_cache" in snap:
        hist["lifecycle"][0]["detail_cache"] = snap.pop("detail_cache")

    templates = os.path.join(HERE, "templates")
    out = os.path.join(args.work, "out")
    shutil.rmtree(out, ignore_errors=True)
    groups, page_data = [], {}
    for page in PAGES:
        h, old_hist_parts, old_page_parts = hist[page]
        manifest = manifests[page]
        if manifest is not None:
            old_page_parts = [p for p in manifest if p != "index.html"]
        if page == "experience":
            scoring, source = scoring_settings(args)
            data = build.build_experience(snap, h, page_data, {p: hist[p][0] for p in PAGES}, scoring, source)
        else:
            data = build.BUILDERS[page](snap, h)
        data["page"], data["links"], data["logo"] = page, build.nav_links(page), snap.get("org_logo")
        page_data[page] = data
        page_dir = os.path.join(out, page)
        html_text, page_files = build.render(templates, page, data)
        written = build.write_page(page_dir, build.DOC_HEAD + html_text, page_files)
        page_paths = ["index.html", *written]
        collect.write_json(os.path.join(page_dir, PAGE_MANIFEST),
                           {"files": {p: os.path.getsize(os.path.join(page_dir, p)) for p in page_paths}})
        # The history's list of page files only counts until a manifest is published.
        # Till then it names what's on the artifact, which stays the old files if
        # this run's page publish fails after its history's.
        history_written = build.save_history(h, os.path.join(page_dir, "data"),
                                             written if manifest is not None else old_page_parts)
        check_size(page, [os.path.join(page_dir, p) for p in [*page_paths, PAGE_MANIFEST, *history_written]])
        history = {f"{page}/{p}": {"from": os.path.join(page_dir, p), "contentType": "text/plain"}
                   for p in history_written}
        files = {f"{page}/index.html": {"from": os.path.join(page_dir, "index.html"), "contentType": "text/html"}}
        files.update({f"{page}/{p}": {"from": os.path.join(page_dir, p), "contentType": "text/plain"}
                      for p in [*written, PAGE_MANIFEST]})
        # Files the last run wrote that this one didn't: remove them from the artifact.
        for p in old_hist_parts:
            history.setdefault(f"{page}/{p}", None)
        for p in old_page_parts:
            files.setdefault(f"{page}/{p}", None)
        print(f"{page}: html={len(html_text)}B files={len(written) + len(history_written)}")
        groups += [
            {"kind": "history", "files": history, "old_bytes": old_hist_bytes[page], "old_count": len(old_hist_parts)},
            {"kind": "page", "files": files,
             "old_bytes": sum(manifest.values()) if manifest is not None else None,
             "old_count": len(manifest) + 1 if manifest is not None
             else (1 + len(old_page_parts) if old_hist_parts else 0)},
        ]

    overview = build.build_overview(snap, {page: hist[page][0] for page in PAGES})
    overview["page"], overview["links"], overview["logo"] = "overview", build.nav_links("overview"), snap.get("org_logo")
    html_text, _ = build.render(templates, "overview", overview)
    if len(html_text) > build.FILE_LIMIT:
        sys.exit(f"FATAL: the overview is {len(html_text)} bytes, over the 16 MB artifact file limit.")
    main_page = os.path.join(out, "index.html")
    with open(main_page, "w") as f:
        f.write(html_text)
    print(f"overview: html={len(html_text)}B")
    publish = batches(main_page, groups, artifact=bool(args.artifact))

    if args.site:
        # The same pages without histories. Claude adds the main page's document head;
        # a plain web server needs it in the file.
        shutil.rmtree(args.site, ignore_errors=True)
        shutil.copytree(out, args.site, ignore=shutil.ignore_patterns("history*"))
        with open(os.path.join(args.site, "index.html"), "w") as f:
            f.write(build.DOC_HEAD + html_text)
        for root, _, _ in os.walk(args.site, topdown=False):
            if not os.listdir(root):
                os.rmdir(root)

    for i, files in enumerate(publish, 1):
        call = {"batch": f"{i}/{len(publish)}", "url": args.artifact, "file_path": main_page, "files": files}
        print("PUBLISH " + json.dumps({k: v for k, v in call.items() if v is not None}, separators=(",", ":")))
    shutil.rmtree(os.path.join(args.work, "collect"), ignore_errors=True)
    os.remove(snap_path)
    print(f"OK computers={computers} generated_at={snap['generated_at']}")


if __name__ == "__main__":
    main()
