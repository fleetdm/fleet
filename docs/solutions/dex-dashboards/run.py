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
together, and so do a history's parts. --artifact is the artifact's URL. --site also writes a static copy of every
page, without histories, for hosting on your own domain.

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
# One Artifact publish carries at most 64 MB and 255 files; one version holds at most
# 256 MB and 511 files, counting the source bundle.
PUBLISH_LIMIT = 60_000_000
PUBLISH_FILES = 250
VERSION_LIMIT = 240_000_000
VERSION_FILES = 500
# A saved snapshot older than this is from an earlier run, not a resumed one.
RESUME_HOURS = 6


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


def batches(main_page, groups, artifact=True):
    """Pack the file groups into publish calls under the size and file limits, in order,
    never splitting a group. Each page has two: its history, then the page with its data
    parts, so a page always matches its data and a history's parts always match each
    other, even when a later batch fails. Without an artifact (a site on your own host),
    there's no version limit to check."""
    def size(files):
        return sum(os.path.getsize(f["from"]) for f in files.values() if f)
    main_size = os.path.getsize(main_page)
    total = main_size + sum(size(g) for g in groups)
    count = 1 + sum(sum(1 for f in g.values() if f) for g in groups)
    if artifact and (total > VERSION_LIMIT or count > VERSION_FILES):
        sys.exit(f"FATAL: the pages are {total} bytes in {count} files, over what one artifact version holds "
                 "(256 MB, 511 files). Shorten the histories or move to a self-hosted site.")
    for g in groups:
        if main_size + size(g) > PUBLISH_LIMIT:
            name = next(iter(g)).split("/")[0]
            what = "history" if any("/data/history" in k for k in g) else "page and its data"
            sys.exit(f"FATAL: {name}'s {what} is {size(g)} bytes, over what one publish carries (64 MB).")
    calls, cur, cur_size = [], {}, main_size
    for g in groups:
        g_size, g_count = size(g), len(g)
        if cur and (cur_size + g_size > PUBLISH_LIMIT or len(cur) + g_count > PUBLISH_FILES):
            calls.append(cur)
            cur, cur_size = {}, main_size
        cur.update(g)
        cur_size += g_size
    calls.append(cur)
    return calls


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

    hist = {}
    for page in PAGES:
        # A previous run's out folder keeps each page's files under data/.
        p = args.indir and (build.find_history(os.path.join(args.indir, page))
                            or build.find_history(os.path.join(args.indir, page, "data")))
        if not args.first_run and page not in FRESH_OK and not p:
            sys.exit(f"FATAL: history for {page} is missing from {args.indir}/{page}. Re-read it from the "
                     "artifact; pass --first-run only when starting over.")
        hist[page] = build.load_history(p) if p else ({}, [], [])
        if p and not p.endswith(build.HISTORY_SUFFIX):
            check_conversion(page, hist[page][0], args.work)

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
        if page == "experience":
            scoring, source = scoring_settings(args)
            data = build.build_experience(snap, h, page_data, {p: hist[p][0] for p in PAGES}, scoring, source)
        else:
            data = build.BUILDERS[page](snap, h)
        data["page"], data["links"] = page, build.nav_links(page)
        page_data[page] = data
        page_dir = os.path.join(out, page)
        html_text, page_files = build.render(templates, page, data)
        written = build.write_page(page_dir, build.DOC_HEAD + html_text, page_files)
        written = build.save_history(h, os.path.join(page_dir, "data"), written) + written
        check_size(page, [os.path.join(page_dir, p) for p in ["index.html", *written]])
        history = {f"{page}/{p}": {"from": os.path.join(page_dir, p), "contentType": "text/plain"}
                   for p in written if p.startswith("data/history")}
        files = {f"{page}/index.html": {"from": os.path.join(page_dir, "index.html"), "contentType": "text/html"}}
        files.update({f"{page}/{p}": {"from": os.path.join(page_dir, p), "contentType": "text/plain"}
                      for p in written if not p.startswith("data/history")})
        # Files the last run wrote that this one didn't: remove them from the artifact.
        for p in old_hist_parts:
            history.setdefault(f"{page}/{p}", None)
        for p in old_page_parts:
            files.setdefault(f"{page}/{p}", None)
        print(f"{page}: html={len(html_text)}B files={len(written)}")
        groups += [history, files]

    overview = build.build_overview(snap, {page: hist[page][0] for page in PAGES})
    overview["page"], overview["links"] = "overview", build.nav_links("overview")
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
