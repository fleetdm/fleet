#!/usr/bin/env python3
"""Collect a compact DEX snapshot from the Fleet REST API.

Reads FLEET_URL and FLEET_API_TOKEN from the environment. Only issues GET
requests. run.py calls collect() directly; run this file on its own to write
a snapshot for debugging:

  collect.py --out snapshot.json

Endpoints used (API-only user allowlist):
  GET /api/v1/fleet/hosts            List hosts (policies, end users, and on smaller fleets software)
  GET /api/v1/fleet/hosts/:id        Get host (exclude_software)
  GET /api/v1/fleet/fleets           List fleets
  GET /api/v1/fleet/reports          List reports
  GET /api/v1/fleet/reports/:id/report  Get report data
  GET /api/v1/fleet/logo             Get organization logo (no token; read when Fleet hosts the logo)
  GET /api/v1/fleet/config           Get configuration (optional: a logo set by URL; a 403 is fine)

DEX_WORKERS (default 8) sets how many requests run at once: host details use
all of them, host pages and reports half each.

Software: on a fleet of more than DEX_SOFTWARE_REPORT_HOSTS computers (5,000) at the
last run with the "DEX - Software - Tracked apps" reports set up, each computer's apps
come from those reports, one small row per computer, instead of its whole software
inventory from List hosts. A computer the reports have no row for yet has no software
entry, so the pages leave it out instead of counting it as having no apps.
DEX_SOFTWARE=report or fleet picks one source either way.

Reports: each finished report is saved under the checkpoint directory, and a report
still being read when the deadline passes is read again by the next call.

Host details: Get host is the only source of battery health, custom host vitals, GeoIP
country, and the marketing model name, which change slowly. A fleet of more than
DEX_DETAIL_ALL computers (2,000) fetches them for each computer every DEX_DETAIL_DAYS
(7), at most DEX_DETAIL_MAX (10,000) a run, longest-waiting first, and reuses the last
values in between. Past DEX_DETAIL_DAYS x DEX_DETAIL_MAX computers (70,000), each
computer waits about computers / DEX_DETAIL_MAX runs instead: 10 at 100,000.
Smaller fleets fetch them for every computer on every run.
"""
import argparse
import base64
import concurrent.futures
import gzip
import datetime as dt
import http.client
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

DEVICE_HEALTH_REPORT = "DEX - Hardware experience - Device health"
OS_HEALTH_REPORT = "DEX - System experience - OS health"
AI_TOOLS_REPORT = "DEX - AI governance - AI tools per host"
# An earlier report that returns one row per tool. Before Fleet 4.93.0 a report
# keeps at most 1,000 rows, so it only covers part of a larger fleet there.
AI_TOOLS_ROWS_REPORT = "DEX - AI Tools - Surfaces AI tools on the host"
# One row per host each. Connectivity and Analytics read these.
DEX_REPORTS = {
    "ai_usage": "DEX - AI governance - AI agent usage per host",
    "wifi": "DEX - Network experience - Wi-Fi signal quality",
    "vpn": "DEX - Network experience - VPN gate",
    "mac_posture": "DEX - System experience - Security posture",
    "win_security": "DEX - Security compliance - Windows firewall status",
    "win_secure_boot": "DEX - Security compliance - Secure Boot status (Windows)",
    "win_tpm": "DEX - Security compliance - TPM status (Windows)",
    "mac_energy": "DEX - Sustainability - Mac energy",
    "mac_sleep": "DEX - Sustainability - Mac sleep settings",
    "win_power": "DEX - Sustainability - Windows power",
    "lin_power": "DEX - Sustainability - Linux power",
    "mac_updates": "DEX - System experience - Pending macOS updates",
}
# Reports that return several rows per host. Each host keeps every row from its latest results.
MANY_ROW_REPORTS = {"mac_updates"}
AI_ROWS_COLUMNS = {"tool_type": "type", "tool_name": "name", "origin": "source", "target_endpoint": "endpoint",
                   "risk_indicators": "risk_flags"}
NOT_COMPUTERS = {"ios", "ipados", "android", "chrome"}
HOST_FIELDS = [
    "id", "display_name", "computer_name", "hostname", "platform", "os_version",
    "hardware_model", "hardware_serial", "hardware_vendor", "cpu_brand", "memory",
    "team_id", "team_name", "status", "seen_time", "uptime", "last_restarted_at",
    "last_enrolled_at", "created_at", "gigs_disk_space_available",
    "percent_disk_space_available", "software_updated_at", "detail_updated_at", "policy_updated_at",
    "disk_encryption_enabled", "orbit_version", "osquery_version", "fleet_desktop_version",
]
SOFTWARE_COLUMNS = ["name", "version", "source", "bundle_identifier", "last_opened_at", "path", "vendor"]
SOFTWARE_REPORTS = {
    "darwin": "DEX - Software - Tracked apps (macOS)",
    "windows": "DEX - Software - Tracked apps (Windows)",
    "linux": "DEX - Software - Tracked apps (Linux)",
}
SOFTWARE_REPORT_HOSTS = int(os.environ.get("DEX_SOFTWARE_REPORT_HOSTS") or 5000)
DETAIL_ALL = int(os.environ.get("DEX_DETAIL_ALL") or 2000)
DETAIL_DAYS = float(os.environ.get("DEX_DETAIL_DAYS") or 7)
DETAIL_MAX = int(os.environ.get("DEX_DETAIL_MAX") or 10000)
# Rows per Get report data request, on Fleet 4.94.0 and later. Earlier versions send every row at once.
REPORT_PAGE = 5000
# Same as build.WARRANTY_VITAL. It's the only custom host vital a page reads, so it's the only
# one kept: the detail cache is published with Hardware lifecycle's history.
WARRANTY_VITAL = os.environ.get("DEX_WARRANTY_VITAL", "AppleCare warranty expiration")
REPORT_NAMES = {"device_health": DEVICE_HEALTH_REPORT, "os_health": OS_HEALTH_REPORT, **DEX_REPORTS}
REPORT_KEYS = [*REPORT_NAMES, "ai_tools"]


def die(msg):
    print(f"FATAL: {msg}", file=sys.stderr)
    sys.exit(2)


# Fleet's own limit for an uploaded logo.
LOGO_MAX = 100 * 1024
# Seconds for all the logo reads together.
LOGO_SECONDS = 20
LOGO_TYPES = {"image/png", "image/jpeg", "image/gif", "image/webp", "image/svg+xml"}


def fetch_logo(url, stop):
    """The image at url as a data: URI, or None. Sends no token, gives up at stop (a
    time.monotonic() value), and never stops the run."""
    left = stop - time.monotonic()
    if left <= 0:
        return None
    body = b""
    try:
        # The URL can come from Fleet's settings, and urlopen() also reads file:, ftp:, and data: URLs.
        if urllib.parse.urlsplit(url).scheme not in ("http", "https"):
            return None
        with urllib.request.urlopen(urllib.request.Request(url, headers={"Accept": "image/*"}), timeout=left) as r:
            kind = (r.headers.get("Content-Type") or "").split(";")[0].strip().lower()
            # The timeout only covers each wait for data, so a slow host is also timed here.
            while len(body) <= LOGO_MAX and (chunk := r.read1(LOGO_MAX)):
                if time.monotonic() > stop:
                    return None
                body += chunk
    except (urllib.error.URLError, http.client.HTTPException, TimeoutError, ValueError, OSError):
        return None
    if kind not in LOGO_TYPES or not body or len(body) > LOGO_MAX:
        return None
    return f"data:{kind};base64,{base64.b64encode(body).decode()}"


def org_logos(fleet):
    """{"light": data URI, "dark": data URI} for the logos Fleet's top nav shows; a missing
    mode falls back to Fleet's mark on the page. The pages keep the image itself, because an
    artifact can't load remote images."""
    stop = time.monotonic() + LOGO_SECONDS
    # An uploaded logo is served without a token, so the API-only user needs no extra endpoint.
    logos = {m: fetch_logo(f"{fleet.url}/api/v1/fleet/logo?mode={m}", stop) for m in ("light", "dark")}
    left = stop - time.monotonic()
    if not all(logos.values()) and left > 0:
        # A logo set by URL is only in the config, which a user limited to the five endpoints can't read.
        req = urllib.request.Request(fleet.url + "/api/v1/fleet/config",
                                     headers={"Authorization": f"Bearer {fleet.token}", "Accept": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=left) as r:
                info = json.loads(r.read()).get("org_info") or {}
        except (urllib.error.URLError, http.client.HTTPException, TimeoutError, ValueError, OSError):
            info = {}
        for m in logos:
            url = info.get(f"org_logo_url_{m}_mode") or ""
            if not logos[m] and url:
                logos[m] = fetch_logo(fleet.url + url if url.startswith("/") else url, stop)
    return {m: v for m, v in logos.items() if v}


class OutOfTime(Exception):
    """The deadline passed partway through a read. The next call reads it again."""


def check_time(deadline):
    if deadline is not None and time.monotonic() > deadline:
        raise OutOfTime()


class Fleet:
    def __init__(self, url, token):
        url = url.strip().rstrip("/")
        if "://" not in url:
            url = "https://" + url.lstrip("/")
        self.url = url
        self.token = token

    def get(self, path, params=None, optional=False):
        """GET a Fleet API path. With optional=True, a 402 (needs Fleet Premium)
        or 404 returns None instead of stopping the run."""
        q = ("?" + urllib.parse.urlencode(params)) if params else ""
        req = urllib.request.Request(
            self.url + path + q,
            headers={"Authorization": f"Bearer {self.token}", "Accept": "application/json",
                     "Accept-Encoding": "gzip"},
        )
        for attempt in range(4):
            try:
                with urllib.request.urlopen(req, timeout=120) as r:
                    body = r.read()
                    if r.headers.get("Content-Encoding") == "gzip":
                        body = gzip.decompress(body)
                    return json.loads(body)
            except urllib.error.HTTPError as e:
                body = e.read()[:300].decode("utf-8", "replace")
                if optional and e.code in (402, 404):
                    return None
                if e.code in (401, 403):
                    die(f"GET {path} returned {e.code}: {body}")
                if e.code >= 500 and attempt < 3:
                    time.sleep(2 ** attempt * 3)
                    continue
                die(f"GET {path} returned {e.code}: {body}")
            except (urllib.error.URLError, TimeoutError) as e:
                if attempt < 3:
                    time.sleep(2 ** attempt * 3)
                    continue
                die(f"GET {path} failed: {e}")
        die(f"GET {path} failed after retries")


def compact_software(sw, keep=None):
    """Software rows as lists in SOFTWARE_COLUMNS order. keep(source, name, path, bundle_id)
    drops rows no page reads, which is most of each host's inventory."""
    out = []
    for s in sw or []:
        paths = s.get("installed_paths") or []
        path = paths[0] if paths else ""
        if keep and not keep(s.get("source") or "", s.get("name") or "", path, s.get("bundle_identifier") or ""):
            continue
        out.append([
            s.get("name") or "",
            s.get("version") or "",
            s.get("source") or "",
            s.get("bundle_identifier") or "",
            s.get("last_opened_at"),
            path,
            s.get("vendor") or "",
        ])
    return out


def report_results(fleet, report_id, deadline=None):
    """Every stored row of one report, a page at a time where Fleet supports it, and
    whether Fleet clipped the report."""
    rows, page, clipped = [], 0, False
    while True:
        check_time(deadline)
        # By host: a host's refresh replaces its rows with new IDs, which keeps its place
        # here but not by ID. Pages are still offsets into live results, so a lower-ID host
        # gaining or losing rows between requests shifts the next page: report_rows()
        # drops repeated rows, and a host skipped that way is read again on the next run.
        rep = fleet.get(f"/api/v1/fleet/reports/{report_id}/report",
                        {"per_page": REPORT_PAGE, "page": page, "order_key": "host_id", "order_direction": "asc"})
        clipped = clipped or bool(rep.get("report_clipped"))
        got = rep.get("results") or []
        rows += got
        # Before 4.94.0 Fleet ignores per_page, sends everything, and leaves out meta.
        if "meta" not in rep or not (rep.get("meta") or {}).get("has_next_results"):
            return rows, clipped
        page += 1


def report_rows(fleet, fleets, name, info=None, many=False, deadline=None):
    """Latest row per host, keyed by host ID as a string, from every copy of a report: global and per fleet.
    With many=True, each host gets {"last_fetched", "rows"} with every row from its latest results.

    Pass a dict as info to learn whether the report exists, whether Fleet clipped it, and
    the scopes it exists in: "global" or fleet IDs.
    """
    rows, seen, source = {}, set(), {}
    info = {} if info is None else info
    info.update(found=False, clipped=False, scopes=[])
    scopes = [{}] + [{"fleet_id": f["id"]} for f in fleets]
    for scope in scopes:
        d = fleet.get("/api/v1/fleet/reports", {**scope, "per_page": 500, "query": name}) or {}
        for r in d.get("reports") or d.get("queries") or []:
            if r.get("name") != name or r["id"] in seen:
                continue
            seen.add(r["id"])
            info["found"] = True
            # Fleet 5 sends fleet_id; older servers team_id. Null is a global report.
            r_fleet = r["fleet_id"] if "fleet_id" in r else r.get("team_id", scope.get("fleet_id"))
            r_scope = "global" if r_fleet is None else r_fleet
            if r_scope not in info["scopes"]:
                info["scopes"].append(r_scope)
            results, clipped = report_results(fleet, r["id"], deadline)
            info["clipped"] = info["clipped"] or clipped
            for row in results:
                hid = str(row.get("host_id"))
                prev = rows.get(hid)
                fetched = row.get("last_fetched") or ""
                if many:
                    # One copy's results per host, so two copies never add up.
                    if prev is None or fetched > (prev["last_fetched"] or ""):
                        prev = rows[hid] = {"last_fetched": row.get("last_fetched"), "rows": []}
                        source[hid] = r["id"]
                    cols = row.get("columns") or {}
                    if fetched == (prev["last_fetched"] or "") and source[hid] == r["id"] and cols not in prev["rows"]:
                        prev["rows"].append(cols)
                elif prev is None or fetched > (prev.get("last_fetched") or ""):
                    rows[hid] = {"last_fetched": row.get("last_fetched"), **(row.get("columns") or {})}
    return rows


def ai_tools(fleet, fleets, deadline=None):
    """Each host's ai_tools rows, from the one-row-per-host report where it has a row."""
    hosts = {}
    for hid, r in report_rows(fleet, fleets, AI_TOOLS_REPORT, deadline=deadline).items():
        try:
            tools = json.loads(r.get("tools") or "[]")
        except ValueError:
            tools = []
        hosts[hid] = {"last_fetched": r.get("last_fetched"), "tools": tools}
    per_host = set(hosts)

    # The per-tool report fills in hosts the per-host report hasn't heard from,
    # such as while a newly added per-host report is still collecting. Each host
    # takes its newest results from one copy of the report, global or per fleet.
    info = {}
    for hid, r in report_rows(fleet, fleets, AI_TOOLS_ROWS_REPORT, info, many=True, deadline=deadline).items():
        if hid not in per_host:
            hosts[hid] = {"last_fetched": r["last_fetched"],
                          "tools": [{AI_ROWS_COLUMNS.get(k, k): v for k, v in row.items()} for row in r["rows"]]}
    report = AI_TOOLS_REPORT if per_host else AI_TOOLS_ROWS_REPORT if hosts else None
    # A clipped per-tool report only matters for the hosts that read it.
    fallback = any(hid not in per_host for hid in hosts)
    return {"report": report, "clipped": info["clipped"] and fallback, "per_host": len(per_host), "hosts": hosts}


def awaiting_enrollment(h):
    """A device assigned to Fleet in Apple Business that hasn't enrolled yet: Fleet lists
    it with only a serial and model. A Mac that enrolled through Apple Business and
    later turned MDM off is also "Pending", but fleetd still reports for it."""
    return h.get("mdm_status") == "Pending" and not h.get("osquery_version")


def iso_time(v):
    """An osquery Unix time as Fleet's API shows it, or None when it's missing or unset (-1)."""
    try:
        t = float(v)
    except (TypeError, ValueError):
        return None
    return dt.datetime.fromtimestamp(t, dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ") if t > 0 else None


def report_software(row, platform):
    """One computer's software rows, in SOFTWARE_COLUMNS order, from its tracked apps report row."""
    try:
        apps = json.loads(row.get("apps") or "[]")
    except ValueError:
        return []
    out = []
    for a in apps:
        if platform == "darwin":
            name, version, bid, last, path = (a + [None] * 5)[:5]
            out.append([name or "", version or "", "apps", bid or "", iso_time(last), path or "", ""])
        elif platform == "windows":
            name, version, vendor, path, last = (a + [None] * 5)[:5]
            out.append([name or "", version or "", "programs", "", iso_time(last), (path or "").strip('"'), vendor or ""])
        else:
            name, version, source, last = (a + [None] * 4)[:4]
            out.append([name or "", version or "", source or "", "", iso_time(last), "", ""])
    return out


def idp_fields(end_users):
    """Only the department and the email domain of the end user from the identity
    provider, never who they are: AI governance groups agent usage by department
    and tells company sign-ins from personal ones by domain."""
    idp = [u for u in end_users or [] if u.get("idp_username") or u.get("idp_department")]
    return {
        "department": next((u["idp_department"] for u in idp if u.get("idp_department")), ""),
        "idp_domains": sorted({u["idp_username"].rsplit("@", 1)[1].lower() for u in idp if "@" in (u.get("idp_username") or "")}),
    }


def idp_fields_of(details):
    return {k: (details or {}).get(k) for k in ("department", "idp_domains")}


def listed_details(h):
    """The host details List hosts returns with populate_policies and populate_end_users:
    each policy's result, and the end user's department and email domains."""
    policies = [p for p in h.get("policies") or [] if p.get("id") is not None]
    return {
        **idp_fields(h.get("end_users")),
        # [policy ID, 1 pass / 0 fail / None no result yet]
        "policies": [[p["id"], {"pass": 1, "fail": 0}.get(p.get("response"))] for p in policies],
        "_policy_info": {str(p["id"]): {
            "name": p.get("name") or "", "description": p.get("description") or "", "resolution": p.get("resolution") or "",
            "critical": bool(p.get("critical")), "platform": p.get("platform") or "",
            # "patch" for the policies Fleet keeps for Fleet-maintained apps; older Fleet has no type.
            "patch": p.get("type") == "patch",
            # A patch policy's query names the app it checks, which Patch velocity matches to its apps.
            **({"query": p.get("query") or ""} if p.get("type") == "patch" else {}),
            "fleet_id": p.get("fleet_id", p.get("team_id"))} for p in policies},
    }


# The Get host fields the pages read, kept between runs in the detail cache.
CACHED_DETAILS = ("vitals", "batteries", "country", "hardware_marketing_name")


def detail(fleet, h):
    """Get host adds custom host vitals (e.g. warranty dates), battery health, the
    marketing model name, and the country from GeoIP, when the Fleet server has a
    GeoIP database."""
    g = fleet.get(f"/api/v1/fleet/hosts/{h['id']}", {"exclude_software": "true"}).get("host") or {}
    return {
        "vitals": {v["name"]: v.get("value") for v in g.get("custom_host_vitals") or [] if v.get("name") == WARRANTY_VITAL},
        "batteries": [{"health": b.get("health"), "cycle_count": b.get("cycle_count")} for b in g.get("batteries") or []],
        "country": (g.get("geolocation") or {}).get("country_iso") or "",
        "hardware_marketing_name": g.get("hardware_marketing_name") or "",
        # List hosts sends end users from Fleet 4.93.0 on. Cached only for computers it sends none for.
        "_idp": idp_fields(g.get("end_users")),
    }


def fetch_report(fleet, fleets, key, deadline=None):
    """One DEX report as {"rows", "info"}. AI tools reads two reports and has no info."""
    if key == "ai_tools":
        return {"rows": ai_tools(fleet, fleets, deadline)}
    info = {}
    return {"rows": report_rows(fleet, fleets, REPORT_NAMES[key], info, key in MANY_ROW_REPORTS, deadline),
            "info": info}


def assemble_reports(got):
    rows = {key: got[key]["rows"] for key in REPORT_KEYS}
    return {"device_health": rows.pop("device_health"), "os_health": rows.pop("os_health"),
            "ai_tools": rows.pop("ai_tools"), "dex": rows,
            "report_info": {key: got[key]["info"] for key in REPORT_NAMES}}


def write_json(path, obj):
    tmp = path + ".tmp"
    with open(tmp, "w") as f:
        json.dump(obj, f, separators=(",", ":"))
    os.replace(tmp, path)


def software_checkpoint(checkpoint, plat):
    return os.path.join(checkpoint, f"software-{plat}.json")


def software_die(checkpoint, msg):
    """Stop, dropping the saved tracked apps reports so the next attempt reads them again."""
    for plat in SOFTWARE_REPORTS:
        if checkpoint and os.path.exists(software_checkpoint(checkpoint, plat)):
            os.remove(software_checkpoint(checkpoint, plat))
    die(msg)


def software_from_reports(fleet, fleets, keep, checkpoint=None, deadline=None):
    """{platform: {"rows": {host ID: software rows}, "scopes", "clipped"}} for each
    "DEX - Software - Tracked apps" report that exists. Scopes are "global" or fleet
    IDs. Each platform is saved to checkpoint as it finishes."""
    out = {}
    for plat, name in SOFTWARE_REPORTS.items():
        path = checkpoint and software_checkpoint(checkpoint, plat)
        if path and os.path.exists(path):
            with open(path) as f:
                got = json.load(f)
        else:
            info = {}
            rows = {hid: [r for r in report_software(row, plat) if not keep or keep(r[2], r[0], r[5], r[3])]
                    for hid, row in report_rows(fleet, fleets, name, info, deadline=deadline).items()}
            got = {"found": info["found"], "rows": rows, "scopes": info["scopes"], "clipped": info["clipped"]}
            if path:
                write_json(path, got)
        if got["found"]:
            out[plat] = got
    return out


def report_covers(found, h):
    """Whether a tracked apps report runs on host h: a global one, or one in its fleet."""
    scopes = found.get(report_platform(h["platform"])) or []
    return "global" in scopes or h["team_id"] in scopes


def report_platform(platform):
    """The SOFTWARE_REPORTS key that covers a host platform."""
    return platform if platform in ("darwin", "windows") else "linux"


def stale(entry, now):
    t = parse_time(entry.get("t"))
    return t is None or (now - t).total_seconds() >= DETAIL_DAYS * 86400


def parse_time(s):
    try:
        return dt.datetime.strptime(s, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=dt.timezone.utc)
    except (TypeError, ValueError):
        return None


def collect(fleet, keep=None, workers=None, per_page=None, checkpoint=None, deadline=None, detail_cache=None):
    """Return the snapshot, or None when the deadline (a time.monotonic() value) passes first.

    With a checkpoint directory, each finished page of hosts (with their software
    and details) and the reports are saved there, so the next call skips them.
    detail_cache is the last run's "detail_cache" from the snapshot: the Get host
    fields of each computer, with when they were fetched.
    """
    workers = workers or int(os.environ.get("DEX_WORKERS") or 8)
    if checkpoint:
        os.makedirs(os.path.join(checkpoint, "pages"), exist_ok=True)
    started = dt.datetime.now(dt.timezone.utc)

    # Fleet Free has no fleets; List fleets answers 402 there.
    fl = fleet.get("/api/v1/fleet/fleets", {"per_page": 500}, optional=True) or {}
    fleets = fl.get("fleets") or fl.get("teams") or []

    mode = (os.environ.get("DEX_SOFTWARE") or "auto").lower()
    report_software_rows, use_reports, found = {}, False, {}
    if mode != "fleet":
        try:
            sw = software_from_reports(fleet, fleets, keep, checkpoint, deadline)
        except OutOfTime:
            return None
        found = {plat: s["scopes"] for plat, s in sw.items()}
        if mode == "report" and not found:
            software_die(checkpoint, "DEX_SOFTWARE=report, but none of the \"DEX - Software - Tracked apps\" reports exist in Fleet.")
        # Computers at the last run (the detail cache holds each one), so reports that
        # are still filling in don't make a large fleet look small. A first run has no
        # cache and counts the computers the reports have rows for.
        known = max(len(detail_cache or {}), sum(len(s["rows"]) for s in sw.values()))
        use_reports = bool(found) and (mode == "report" or known > SOFTWARE_REPORT_HOSTS)
        clipped = [SOFTWARE_REPORTS[p] for p, s in sw.items() if s["clipped"]]
        if use_reports and clipped:
            msg = (f"Fleet clipped {', '.join(clipped)}: before Fleet 4.93.0 a report keeps at most 1,000 rows, "
                   "so computers past those would show no apps.")
            if mode == "report":
                software_die(checkpoint, msg + " Upgrade Fleet or set DEX_SOFTWARE=fleet.")
            print(msg + " Reading software from List hosts instead.", file=sys.stderr)
            use_reports = False
        if use_reports:
            for s in sw.values():
                report_software_rows.update(s["rows"])
    per_page = per_page or (100 if use_reports else 20)

    cache = {hid: {**e, "vitals": {k: v for k, v in e["vitals"].items() if k == WARRANTY_VITAL}} if e.get("vitals") else e
             for hid, e in (detail_cache or {}).items()}
    # Small fleets refresh every computer's details each run, as the cache is new or small.
    refresh_all = len(cache) <= DETAIL_ALL
    # Past DETAIL_MAX due a run, the longest-waiting go first, never-fetched computers
    # (no time) ahead of all, so every computer gets its turn whatever its page.
    due = sorted((e.get("t") or "", hid) for hid, e in cache.items() if stale(e, started))
    first_due = {hid for _, hid in due[:DETAIL_MAX]}
    refreshed = 0

    done, last = {}, None
    if checkpoint:
        for name in os.listdir(os.path.join(checkpoint, "pages")):
            if name.endswith(".json"):
                path = os.path.join(checkpoint, "pages", name)
                with open(path) as f:
                    page = json.load(f)
                # Saved by an attempt with another page size or software source, such as
                # before switching to DEX_SOFTWARE=fleet: its offsets don't line up.
                if page.get("per_page") != per_page or page.get("reports") != use_reports:
                    os.remove(path)
                    continue
                done[page["page"]] = page
                refreshed += len(page.get("cache") or {})
                if page["last"]:
                    last = page["page"] if last is None else min(last, page["page"])

    def fetch_page(n):
        params = {"per_page": per_page, "page": n, "order_key": "id",
                  "populate_policies": "true", "populate_end_users": "true"}
        if not use_reports:
            params["populate_software"] = "without_vulnerability_details"
        d = fleet.get("/api/v1/fleet/hosts", params)
        hosts, software, listed = [], {}, {}
        for h in d.get("hosts") or []:
            row = {k: h.get(k) for k in HOST_FIELDS}
            # Fleet 5 sends only fleet_id/fleet_name; older servers only team_id/team_name.
            row["team_id"] = h.get("fleet_id", h.get("team_id"))
            row["team_name"] = h.get("fleet_name", h.get("team_name"))
            row["failing_policies"] = (h.get("issues") or {}).get("failing_policies_count")
            # Fleet Premium only; Fleet Free leaves it out.
            row["critical_vulns"] = (h.get("issues") or {}).get("critical_vulnerabilities_count")
            row["mdm_status"] = (h.get("mdm") or {}).get("enrollment_status")
            hosts.append(row)
            hid = str(h["id"])
            if not use_reports:
                software[hid] = compact_software(h.get("software"), keep)
            elif hid in report_software_rows:
                software[hid] = report_software_rows[hid]
            listed[hid] = listed_details(h)
        return hosts, software, listed

    report_dir = os.path.join(checkpoint, "reports") if checkpoint else None
    got_reports = {}
    if report_dir:
        os.makedirs(report_dir, exist_ok=True)
        for key in REPORT_KEYS:
            path = os.path.join(report_dir, key + ".json")
            if os.path.exists(path):
                with open(path) as f:
                    got_reports[key] = json.load(f)
    report_pool = concurrent.futures.ThreadPoolExecutor(max_workers=max(1, workers // 2))
    # Read while the hosts load, so slow logo hosts don't use up time after collection.
    logos = report_pool.submit(org_logos, fleet)
    report_futures = {key: report_pool.submit(fetch_report, fleet, fleets, key, deadline)
                      for key in REPORT_KEYS if key not in got_reports}

    def save_reports():
        for key, f in list(report_futures.items()):
            if not f.done():
                continue
            del report_futures[key]
            if isinstance(f.exception(), OutOfTime):
                continue
            got_reports[key] = f.result()  # re-raises a die() from the worker
            if report_dir:
                write_json(os.path.join(report_dir, key + ".json"), got_reports[key])

    page_pool = concurrent.futures.ThreadPoolExecutor(max_workers=max(1, workers // 2))
    detail_pool = concurrent.futures.ThreadPoolExecutor(max_workers=workers)
    pending_pages, pending_details = {}, {}
    next_page = 0
    try:
        while True:
            save_reports()
            out_of_time = deadline is not None and time.monotonic() > deadline
            while (not out_of_time and len(pending_pages) < max(1, workers // 2)
                   and (last is None or next_page <= last)):
                if next_page not in done:
                    pending_pages[next_page] = page_pool.submit(fetch_page, next_page)
                next_page += 1
            if not pending_pages and not pending_details:
                break
            waiting = list(pending_pages.values()) + [f for fs in pending_details.values() for f in fs[3].values()]
            concurrent.futures.wait(waiting, timeout=5, return_when=concurrent.futures.FIRST_COMPLETED)
            for n, f in list(pending_pages.items()):
                if not f.done():
                    continue
                del pending_pages[n]
                hosts, software, listed = f.result()
                if len(hosts) < per_page:
                    last = n if last is None else min(last, n)
                hosts = [h for h in hosts if not awaiting_enrollment(h)]
                if use_reports:
                    uncovered = sorted({(SOFTWARE_REPORTS[report_platform(h["platform"])], h["team_name"] or "Unassigned")
                                        for h in hosts if h["platform"] and h["platform"] not in NOT_COMPUTERS
                                        and not report_covers(found, h)})
                    if uncovered:
                        names = ", ".join(f'"{name}" for {fleet_name}' for name, fleet_name in uncovered)
                        software_die(checkpoint, f"Software comes from the tracked apps reports, but no global or fleet report runs "
                            f"on some computers: {names}. They would show no apps. Add the report globally or to "
                            "that fleet from dex-reports.yml, or set DEX_SOFTWARE=fleet.")
                ids = {str(h["id"]) for h in hosts}
                software = {k: v for k, v in software.items() if k in ids}
                listed = {k: v for k, v in listed.items() if k in ids}
                futs = {}
                for h in hosts:
                    hid = str(h["id"])
                    if not h["platform"] or h["platform"] in NOT_COMPUTERS:
                        continue
                    if (refresh_all or hid not in cache or hid in first_due) and refreshed < DETAIL_MAX:
                        futs[hid] = detail_pool.submit(detail, fleet, h)
                        refreshed += 1
                pending_details[n] = (hosts, software, listed, futs)
            for n, (hosts, software, listed, futs) in list(pending_details.items()):
                if all(f.done() for f in futs.values()):
                    del pending_details[n]
                    stamp = started.strftime("%Y-%m-%dT%H:%M:%SZ")
                    fresh = {}
                    for hid, f in futs.items():
                        g = f.result()
                        fresh[hid] = {"t": stamp, **{k: v for k, v in g.items() if k != "_idp"}}
                        if any(g["_idp"].values()) and not any(idp_fields_of(listed.get(hid)).values()):
                            fresh[hid]["idp"] = g["_idp"]
                    page = {"page": n, "per_page": per_page, "reports": use_reports, "last": len(hosts) < per_page,
                            "hosts": hosts, "software": software, "listed": listed, "cache": fresh}
                    done[n] = page
                    if checkpoint:
                        write_json(os.path.join(checkpoint, "pages", f"{n:06d}.json"), page)
        if report_futures:
            timeout = None if deadline is None else max(0, deadline - time.monotonic())
            concurrent.futures.wait(report_futures.values(), timeout=timeout)
        save_reports()
    finally:
        page_pool.shutdown(wait=True)
        detail_pool.shutdown(wait=True)
        report_pool.shutdown(wait=False, cancel_futures=True)

    if last is None or any(n not in done for n in range(last + 1)) or len(got_reports) < len(REPORT_KEYS):
        return None
    reports = assemble_reports(got_reports)
    hosts, software, listed, policies = [], {}, {}, {}
    for n in range(last + 1):
        hosts += done[n]["hosts"]
        software.update(done[n]["software"])
        listed.update(done[n]["listed"])
        cache.update(done[n]["cache"])
    computers = {str(h["id"]) for h in hosts if h["platform"] and h["platform"] not in NOT_COMPUTERS}
    cache = {hid: e for hid, e in cache.items() if hid in computers}
    # A computer this run had no room for waits with no time, first in line next run.
    cache.update({hid: {"t": None} for hid in computers - set(cache)})
    details = {}
    for hid in computers:
        d = dict(listed.get(hid) or {})
        policies.update(d.pop("_policy_info", {}))
        e = cache.get(hid) or {}
        # Before Fleet 4.93.0, List hosts leaves end users out; Get host has them, kept
        # in the cache between refreshes. Once List hosts sends them, they win.
        if any(idp_fields_of(d).values()):
            e.pop("idp", None)
        else:
            d.update(e.get("idp") or {})
        details[hid] = {**d, **{k: e[k] for k in CACHED_DETAILS if k in e}}
    return {
        "schema": 1,
        "generated_at": started.strftime("%Y-%m-%dT%H:%M:%SZ"),
        "fleet_url": fleet.url,
        "org_logo": logos.result(),
        "fleets": [{"id": f["id"], "name": f["name"], "windows_updates": (f.get("mdm") or {}).get("windows_updates")}
                   for f in fleets],
        "hosts": hosts,
        "software_columns": SOFTWARE_COLUMNS,
        "software": software,
        "software_source": {"source": "report" if use_reports else "fleet",
                            "computers_with_rows": sum(1 for hid in computers if software.get(hid))},
        "host_details": details,
        "detail_cache": cache,
        "details_fetched": sum(len(done[n]["cache"]) for n in range(last + 1)),
        "policies": policies,
        **reports,
    }


def from_env():
    url, token = os.environ.get("FLEET_URL"), os.environ.get("FLEET_API_TOKEN")
    if not url or not token:
        die("FLEET_URL and FLEET_API_TOKEN must be set")
    return Fleet(url, token)


def summary(snap):
    n_sw = sum(len(v) for v in snap["software"].values())
    src = snap.get("software_source") or {}
    return (f"hosts={len(snap['hosts'])} software_rows={n_sw} software_from={src.get('source')} "
            f"details_fetched={snap.get('details_fetched')} device_health={len(snap['device_health'])} "
            f"os_health={len(snap['os_health'])} ai_tools={len(snap['ai_tools']['hosts'])} "
            f"dex_reports={sum(1 for v in snap['report_info'].values() if v['found'])}")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", required=True)
    ap.add_argument("--per-page", type=int)
    args = ap.parse_args()
    sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
    import build
    snap = collect(from_env(), keep=build.keep_software_row, per_page=args.per_page)
    write_json(args.out, snap)
    print(f"{summary(snap)} bytes={os.path.getsize(args.out)}")


if __name__ == "__main__":
    main()
