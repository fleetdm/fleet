#!/usr/bin/env python3
"""Build a DEX dashboard page from a collect.py snapshot.

  build.py --page lifecycle|software|patch|... --snapshot snap.json \
           --templates DIR --history in/history.gz.txt --out DIR
  build.py --page overview --snapshot snap.json --templates DIR --out DIR \
           --page-history lifecycle=DIR/data/history.gz.txt ...

run.py builds every page in one process; this command line builds one, for
debugging. The history carries state between runs (strain days, version
first-seen dates); leave --history out on the first run. A dashboard's data and
history are compressed files under data/ (see encode()), split into parts when
big: the page fetches its data files, and the history lists its parts. A history
from before compression (history.json) still loads. The overview keeps no history:
it reads the histories the other pages just wrote.
"""
import argparse
import base64
import copy
import datetime as dt
import gzip
import hashlib
import html
import json
import os
import re
import sys

STALE_DAYS = 30
WARRANTY_VITAL = os.environ.get("DEX_WARRANTY_VITAL", "AppleCare warranty expiration")
PATCH_SLA_DAYS = 14
PATCH_TIMED_DAYS = 90
# Fewer days of timed updates on a fleet so large that 90 would pass PATCH_HOST_DAYS
# computer-days (about 44,000 computers; 40 days at 100,000), so the patch history
# still fits in one publish.
PATCH_HOST_DAYS = int(os.environ.get("DEX_PATCH_HOST_DAYS") or 4_000_000)
PATCH_MIN_DAYS = 30
# A queued macOS update still waiting after this many days is likely stuck.
QUEUED_STUCK_DAYS = 7
IDLE_DAYS = 90
MIN_INSTALLS = 3
TREND_DAYS = 366
# Intel and AMD CPUs count as old this many years after their release year.
OLD_CPU_YEARS = 4
NOT_COMPUTERS = {"ios", "ipados", "android", "chrome"}

# Apple silicon release years by generation and tier. Intel Macs are
# treated as older than any Apple silicon. SOFA's Mac models raise the current
# generation when Apple ships a newer one than this.
CURRENT_APPLE_GEN = 5
CHIP_YEARS = {
    1: {"base": 2020, "pro": 2021, "max": 2021, "ultra": 2022},
    2: {"base": 2022, "pro": 2023, "max": 2023, "ultra": 2023},
    3: {"base": 2023, "pro": 2023, "max": 2023, "ultra": 2025},
    4: {"base": 2024, "pro": 2024, "max": 2024},
    5: {"base": 2025},
}
# First release year of each Intel Core generation and AMD Ryzen series.
# A computer can't be newer than its CPU, so these are lower bounds on age.
INTEL_CORE_YEARS = {4: 2013, 5: 2015, 6: 2015, 7: 2016, 8: 2017, 9: 2018, 10: 2019,
                    11: 2020, 12: 2021, 13: 2022, 14: 2023}
INTEL_ULTRA_YEARS = {1: 2023, 2: 2024}
RYZEN_YEARS = {1: 2017, 2: 2018, 3: 2019, 4: 2020, 5: 2020, 6: 2022, 7: 2022, 8: 2024, 9: 2024}

VIRTUAL_RE = re.compile(
    r"qemu|vmware|virtualbox|innotek|parallels|\bxen\b|\bkvm\b|bochs|hyper-v|virtual machine|"
    r"virtual cpu|\(virtual\)|virtualmac|droplet|digitalocean|amazon ec2|google compute", re.I)

SUPPORT_RE = re.compile(
    r"(uninstall|helper|updater|update assistant|installer|diagnostic|crash ?report|"
    r"pluginservice|launchagent|login item|\bagent\b|\bdaemon\b|\bservice\b)", re.I)
# Agents IT deploys everywhere. They are opened by the system, not by people,
# so they are never seats to reclaim.
MANAGED_AGENTS = {
    "fleet desktop", "fleet osquery", "fleet-osquery", "orbit", "nudge", "santa", "okta verify",
    "falcon", "crowdstrike windows sensor", "sentinelone", "sentinel agent", "jamf connect",
    "self service", "munki", "managed software center", "company portal",
}
# Windows components, runtimes, and drivers. The Windows counterpart of
# leaving Apple's own apps out on macOS.
WINDOWS_BUILTIN_RE = re.compile(
    r"^(microsoft\.|microsoftwindows\.|windows\.|windows |microsoft edge|microsoft store|"
    r"microsoft onedrive|microsoft update|microsoft visual c\+\+|microsoft \.net|"
    r"microsoft windows desktop runtime|microsoft gameinput|microsoft teams meeting add-in|"
    r"[0-9a-f]{8}-[0-9a-f]{4}-|intel\(r\)|nvidia|amd )|"
    r"webview2|redistributable|runtime\b|\bsdk\b|\bdriver|chipset|firmware|realtek|"
    r"thunderbolt|bluetooth|health tools|pc health check|\.exe$", re.I)
# Microsoft publishes Windows' own apps too, so only its licensed products count.
MICROSOFT_SEATS_RE = re.compile(
    r"^microsoft (365|office|teams|visio|project|visual studio|power bi|sql server management)|"
    r"^(ms)?teams$|visual studio code", re.I)
# Linux packages are mostly the OS itself, so only these desktop apps count
# as seats. Package name -> (display name, vendor).
LINUX_DESKTOP_APPS = {
    "google-chrome-stable": ("Google Chrome", "Google"), "chromium": ("Chromium", "Chromium"),
    "chromium-browser": ("Chromium", "Chromium"), "firefox": ("Mozilla Firefox", "Mozilla"),
    "microsoft-edge-stable": ("Microsoft Edge", "Microsoft"), "brave-browser": ("Brave", "Brave"),
    "code": ("Visual Studio Code", "Microsoft"), "cursor": ("Cursor", "Cursor"),
    "sublime-text": ("Sublime Text", "Sublime HQ"), "slack-desktop": ("Slack", "Slack"),
    "slack": ("Slack", "Slack"), "zoom": ("Zoom", "Zoom"), "teams-for-linux": ("Teams for Linux", "Teams for Linux"),
    "1password": ("1Password", "1Password"), "docker-desktop": ("Docker Desktop", "Docker"),
    "spotify-client": ("Spotify", "Spotify"), "discord": ("Discord", "Discord"),
    "signal-desktop": ("Signal", "Signal"), "postman": ("Postman", "Postman"),
    "dbeaver-ce": ("DBeaver", "DBeaver"), "obsidian": ("Obsidian", "Obsidian"),
    "insomnia": ("Insomnia", "Kong"), "vlc": ("VLC", "VideoLAN"), "gimp": ("GIMP", "GIMP"),
    "inkscape": ("Inkscape", "Inkscape"), "libreoffice-core": ("LibreOffice", "The Document Foundation"),
    "thunderbird": ("Thunderbird", "Mozilla"), "wireshark": ("Wireshark", "Wireshark"),
    "virtualbox": ("VirtualBox", "Oracle"), "remmina": ("Remmina", "Remmina"),
    "keepassxc": ("KeePassXC", "KeePassXC"), "github-desktop": ("GitHub Desktop", "GitHub"),
    "warp-terminal": ("Warp", "Warp"), "claude-desktop": ("Claude", "Anthropic"),
}
# Linux apps whose vendors ship their own packages, so a version means the same
# thing on every distribution. The distribution's own builds (LibreOffice, VLC,
# Ubuntu's Firefox snap wrapper) update with the OS, so Patch velocity skips them.
LINUX_VENDOR_PACKAGES = {
    "google-chrome-stable", "microsoft-edge-stable", "brave-browser", "code", "cursor", "sublime-text",
    "slack-desktop", "zoom", "teams-for-linux", "1password", "docker-desktop", "spotify-client", "discord",
    "signal-desktop", "dbeaver-ce", "obsidian", "insomnia", "warp-terminal", "github-desktop", "claude-desktop",
}
VENDOR_NAMES = {
    "microsoft": "Microsoft", "adobe": "Adobe", "google": "Google", "jetbrains": "JetBrains",
    "docker": "Docker", "tinyspeck": "Slack", "zoom": "Zoom", "agilebits": "1Password",
    "1password": "1Password", "okta": "Okta", "github": "GitHub", "mozilla": "Mozilla",
    "anthropic": "Anthropic", "openai": "OpenAI", "figma": "Figma", "parallels": "Parallels",
    "vmware": "VMware", "grammarly": "Grammarly", "logi": "Logitech", "logitech": "Logitech",
    "sublimetext": "Sublime HQ", "notion": "Notion", "linear": "Linear", "loom": "Loom",
    "postmanlabs": "Postman", "electron": "Electron", "utmapp": "UTM", "googlecode": "iTerm2",
    "brave": "Brave", "operasoftware": "Opera", "vivaldi": "Vivaldi", "spotify": "Spotify",
    "dropbox": "Dropbox", "getdropbox": "Dropbox", "box": "Box", "cisco": "Cisco",
    "webex": "Webex", "amazon": "Amazon", "amazonaws": "AWS", "hnc": "Discord",
    "anysphere": "Cursor", "warp": "Warp", "raycast": "Raycast", "obsproject": "OBS",
    "videolan": "VideoLAN", "wireshark": "Wireshark", "iterm2": "iTerm2", "macpaw": "MacPaw",
    "digidna": "DigiDNA", "kandji": "Kandji", "jamf": "Jamf", "fleetdm": "Fleet",
    "blackmagic-design": "Blackmagic Design", "winehq": "WineHQ", "macadmins": "Mac Admins",
    "northpolesec": "North Pole Security", "simplemdm": "SimpleMDM",
    "slacktechnologies": "Slack", "zoomvideocommunications": "Zoom", "zoomcommunications": "Zoom",
    "googleinc": "Google", "mozillafoundation": "Mozilla", "anthropicpbc": "Anthropic",
    "adobesystems": "Adobe", "dockerinc": "Docker", "githubinc": "GitHub", "jetbrainss.r.o": "JetBrains", "jetbrainssro": "JetBrains",
}
WRAPPER_VENDORS = {"todesktop", "electron", "github.electron", "nativefier"}


# ---------------------------------------------------------------- helpers

def parse_ts(s):
    if not s:
        return None
    try:
        return dt.datetime.strptime(s[:19], "%Y-%m-%dT%H:%M:%S").replace(tzinfo=dt.timezone.utc)
    except ValueError:
        return None


def days_between(a, b):
    return (b - a).total_seconds() / 86400


def host_name(h):
    return h.get("display_name") or h.get("computer_name") or h.get("hostname") or f"Host {h['id']}"


def platform_of(h):
    """macos, windows, or linux. None for phones, tablets, and Chromebooks."""
    p = h.get("platform") or ""
    if p == "darwin":
        return "macos"
    if p == "windows":
        return "windows"
    if p in NOT_COMPUTERS or not p:
        return None
    return "linux"


def is_virtual(h):
    text = " ".join(str(h.get(k) or "") for k in ("hardware_vendor", "hardware_model", "cpu_brand"))
    return bool(VIRTUAL_RE.search(text))


def vkey(v):
    """Natural sort key for version strings like '7.2.2 (88465)' or 'Build 4215'."""
    parts = re.findall(r"\d+|[A-Za-z]+", v or "")
    return [(0, int(p), "") if p.isdigit() else (1, 0, p.lower()) for p in parts]


def vcmp(a, b):
    ka, kb = vkey(a), vkey(b)
    return (ka > kb) - (ka < kb)


def vendor(snap, name):
    """A source vendor.py fetched ("macos", "windows", or "fleetd"), or None when it failed."""
    v = (snap.get("vendor") or {}).get(name)
    return v if v and "error" not in v else None


def quantile(xs, q):
    xs = sorted(xs)
    if not xs:
        return None
    i = (len(xs) - 1) * q
    lo, hi = int(i), min(int(i) + 1, len(xs) - 1)
    return xs[lo] + (xs[hi] - xs[lo]) * (i - lo)


def software_rows(snap, hid):
    """Software rows as (name, version, source, bundle_id, last_opened, path, vendor)."""
    for r in snap["software"].get(hid, []):
        yield (*r[:6], r[6] if len(r) > 6 else "")


def intel_core_gen(brand):
    if (m := re.search(r"(\d+)th Gen", brand, re.I)):
        return int(m.group(1))
    if not (m := re.search(r"\bi[3579]-(\d{4,5})", brand)):
        return None
    digits = m.group(1)
    # 10th gen and later model numbers start with the generation (i7-1365U, i7-12700).
    if digits[0] == "1" and 10 <= int(digits[:2]) <= 14:
        return int(digits[:2])
    return int(digits[0])


def parse_cpu(brand, this_year, current_gen=CURRENT_APPLE_GEN):
    """CPU label, family, release year, and whether it's old enough to refresh."""
    b = re.sub(r"\s+", " ", (brand or "").replace("(R)", "").replace("(TM)", "")).strip()
    m = re.search(r"\bApple M(\d+)(?: (Pro|Max|Ultra))?\b", b, re.I)
    if m:
        gen, tier = int(m.group(1)), (m.group(2) or "base").lower()
        years = CHIP_YEARS.get(gen, {})
        behind = max(0, current_gen - gen)
        return {"label": f"M{gen}" + ("" if tier == "base" else " " + tier.title()), "family": f"Apple M{gen}",
                "year": years.get(tier) or years.get("base"), "gens_behind": behind, "old": behind >= 3}
    year, family, label = None, None, b or "Unknown"
    if re.search(r"\bintel\b", b, re.I):
        if (m := re.search(r"Core Ultra \d+ (\d)\d\d", b, re.I)):
            series = int(m.group(1))
            year, family = INTEL_ULTRA_YEARS.get(series), f"Intel Core Ultra {series}00"
        elif (gen := intel_core_gen(b)):
            year, family = INTEL_CORE_YEARS.get(gen), f"Intel Core {gen}th gen"
        elif (m := re.search(r"\bN(\d)(\d)\d\b", b)):
            year, family = (2025 if m.group(2) == "5" else 2023), "Intel N-series"
        else:
            family = "Intel (other)"
        label = re.sub(r"^\d+th Gen ", "", b)
    elif re.search(r"\bryzen\b", b, re.I):
        if re.search(r"Ryzen AI Max", b, re.I):
            year, family = 2025, "AMD Ryzen AI Max"
        elif (m := re.search(r"Ryzen AI \d+(?: HX)?(?: PRO)? (\d)\d\d", b, re.I)):
            year, family = 2024, f"AMD Ryzen AI {m.group(1)}00"
        elif (m := re.search(r"Ryzen (?:Threadripper )?(?:PRO )?\d+ (?:PRO )?(\d)\d{3}", b, re.I)):
            series = int(m.group(1))
            year, family = RYZEN_YEARS.get(series), f"AMD Ryzen {series}000"
        else:
            family = "AMD Ryzen (other)"
        label = re.sub(r" w/ Radeon.*$| with Radeon.*$| \d+-Core Processor$", "", b, flags=re.I)
    elif re.search(r"snapdragon", b, re.I):
        year, family = 2024, "Snapdragon X"
    if family is None:
        return None
    return {"label": label, "family": family, "year": year, "gens_behind": None,
            "old": bool(year and this_year - year >= OLD_CPU_YEARS)}


def host_map(hosts, ids):
    return {hid: {"n": host_name(hosts[hid]), "f": hosts[hid].get("team_name") or "Unassigned",
                  "p": platform_of(hosts[hid])} for hid in ids}


def is_active(h, now):
    seen = parse_ts(h.get("seen_time"))
    return bool(seen and days_between(seen, now) <= STALE_DAYS)


def load_json(path, default):
    if not path or not os.path.exists(path) or os.path.getsize(path) == 0:
        return default
    with open(path) as f:
        return json.load(f)


# Claude artifacts take at most 16 MB per file. Data files are JSON compressed with
# gzip, then base64-encoded so the artifact serves them as text (it refuses gzip
# files): about a fifth the size of the JSON. Data bigger than PART_BYTES of JSON is
# split into parts; any part that still encodes to more than ENCODED_LIMIT is split
# smaller.
PART_BYTES = int(os.environ.get("DEX_PART_BYTES") or 40_000_000)
FILE_LIMIT = 16_000_000
ENCODED_LIMIT = 15_000_000
GZ = ".gz.txt"
# Histories kept in Git (the GitHub Actions setup) stay plain JSON: Git stores each
# run's change to a JSON file as a small delta, but a compressed file as a new file.
HISTORY_JSON = (os.environ.get("DEX_HISTORY_FORMAT") or "").lower() == "json"
HISTORY_SUFFIX = ".json" if HISTORY_JSON else GZ


def dumps(obj):
    return json.dumps(obj, separators=(",", ":"))


def encode(obj):
    # mtime=0 so the same data always encodes to the same file.
    return base64.b64encode(gzip.compress(dumps(obj).encode(), 9, mtime=0)).decode("ascii")


def decode(text):
    return json.loads(gzip.decompress(base64.b64decode(text)))


def read_data(path):
    """A data file in either format: compressed (.gz.txt) or, from before, plain JSON."""
    if not os.path.exists(path) or os.path.getsize(path) == 0:
        return None
    with open(path) as f:
        return decode(f.read()) if path.endswith(GZ) else json.load(f)


def split_parts(obj, limit):
    """Keep obj whole when its JSON fits in limit bytes. Otherwise move its biggest
    top-level values into parts, splitting long lists and dicts across parts.
    Returns (head, [part, ...]) in the order merge_part() applies them."""
    if len(dumps(obj)) <= limit:
        return obj, []
    head = dict(obj)
    sizes = sorted(((len(dumps(v)), k) for k, v in obj.items()), reverse=True)
    parts, chunk, chunk_size = [], [], 0

    def flush(key, merge):
        nonlocal chunk, chunk_size
        if chunk:
            parts.append({"key": key, "merge": merge, "value": dict(chunk) if merge == "dict" else chunk})
        chunk, chunk_size = [], 0

    for size, key in sizes:
        if len(dumps(head)) <= limit // 4:
            break
        value = head.pop(key)
        if isinstance(value, (list, dict)) and size > limit:
            merge = "dict" if isinstance(value, dict) else "list"
            for item in (value.items() if merge == "dict" else value):
                item_size = len(dumps(list(item) if merge == "dict" else item)) + 1
                if item_size > limit:
                    raise ValueError(f"one {key} entry is {item_size} bytes, over the {limit}-byte part size")
                if chunk_size + item_size > limit:
                    flush(key, merge)
                chunk.append(item)
                chunk_size += item_size
            flush(key, merge)
        else:
            if size > limit:
                raise ValueError(f"{key} is {size} bytes and can't be split")
            parts.append({"key": key, "merge": "value", "value": value})
    return head, parts


def encode_files(obj, layout, enc=encode):
    """{published name: encoded text} for obj, each file under ENCODED_LIMIT.
    layout(head, parts) names the files and returns {name: object}."""
    limit = PART_BYTES
    while True:
        files = {name: enc(o) for name, o in layout(*split_parts(obj, limit)).items()}
        if all(len(t) <= ENCODED_LIMIT for t in files.values()):
            return files
        if limit < 1_000_000:
            raise ValueError("data won't split into files under the artifact's file size limit")
        limit //= 2


def merge_part(target, part):
    key, value = part["key"], part["value"]
    if part["merge"] == "list":
        target.setdefault(key, []).extend(value)
    elif part["merge"] == "dict":
        target.setdefault(key, {}).update(value)
    else:
        target[key] = value


def find_history(folder):
    """A page's history file in folder, compressed or from before: None when there's none."""
    for name in ("history" + GZ, "history.json"):
        path = os.path.join(folder, name)
        if os.path.exists(path) and os.path.getsize(path) > 0:
            return path
    return None


def load_history(path):
    """(history, files it was read from, page files the last run wrote), with files as
    published paths ("data/history.gz.txt"). Parts sit next to the history file, under
    the names it lists."""
    head = read_data(path) or {}
    names = head.pop("__parts__", [])
    page_parts = head.pop("__page_parts__", [])
    for name in names:
        part = read_data(os.path.join(os.path.dirname(path), os.path.basename(name)))
        if part is None:
            sys.exit(f"FATAL: {path} lists {name}, which is missing. Read it from the artifact too.")
        merge_part(head, part)
    return head, ["data/" + os.path.basename(path), *names], page_parts


def save_history(hist, data_dir, page_parts):
    """Write the history, in parts when it's big, into data_dir. Returns the published
    paths written, "data/history.gz.txt" (or .json) first."""
    def layout(head, parts):
        names = [f"data/history-{i}{HISTORY_SUFFIX}" for i in range(1, len(parts) + 1)]
        head = {**head, **({"__parts__": names} if names else {}), **({"__page_parts__": page_parts} if page_parts else {})}
        return {"data/history" + HISTORY_SUFFIX: head, **dict(zip(names, parts))}
    files = encode_files(hist, layout, dumps if HISTORY_JSON else encode)
    os.makedirs(data_dir, exist_ok=True)
    for name, text in files.items():
        with open(os.path.join(data_dir, os.path.basename(name)), "w") as f:
            f.write(text)
    return list(files)


def history_digest(hist):
    # Sorted keys: a history read back from parts can list its keys in another order.
    return hashlib.sha256(json.dumps(hist, sort_keys=True, separators=(",", ":")).encode()).hexdigest()


def trim_daily(daily, keep_days, today):
    cutoff = (today - dt.timedelta(days=keep_days)).isoformat()
    return {k: v for k, v in daily.items() if k >= cutoff}


def count_into(day, fleet, plat, **counts):
    """Daily trend counts are kept per fleet and platform, so the page's filters can sum them."""
    row = day.setdefault(f"{fleet}|{plat}", {})
    for k, v in counts.items():
        if v:
            row[k] = row.get(k, 0) + v


def save_trend(hist, today, day):
    """Store today's counts and return the trend as [[date, counts], ...]."""
    trend = trim_daily({**hist.get("trend", {}), today.isoformat(): day}, TREND_DAYS, today)
    hist["trend"] = trend
    return [[d, trend[d]] for d in sorted(trend)]


# ---------------------------------------------------------------- lifecycle

def strain_today(swap, uptime_days):
    """swap_pressure tiers count swap-ins since boot, so weigh them by uptime."""
    if uptime_days is None:
        return False, False
    pressured = (swap == "severe" and uptime_days < 7) or (swap == "elevated" and uptime_days < 2)
    severe = swap == "severe" and uptime_days < 3
    return pressured, severe


def lifecycle_verdict(m):
    old = m["old"]
    if m["battery_service"]:
        return "refresh" if old else "battery"
    if m["windows10"]:
        return "refresh" if old else "investigate"
    rep, prs = m["days_reporting"], m["days_pressured"]
    sustained = rep >= 5 and prs >= max(3, rep * 0.5)
    if sustained:
        return "refresh" if old else "investigate"
    if m["pressured_now"] or m["battery_score"] == "degraded":
        return "watch"
    return "defer" if old else "healthy"


def build_lifecycle(snap, hist):
    now = parse_ts(snap["generated_at"])
    today = now.date()
    hist.setdefault("schema", 1)
    hist.setdefault("since", today.isoformat())
    strain = hist.setdefault("strain", {})
    details = snap.get("host_details", {})
    dh_rows = snap.get("device_health", {})
    current_gen = max(CURRENT_APPLE_GEN, (vendor(snap, "macos") or {}).get("chip_gen") or 0)

    devices = []
    for h in snap["hosts"]:
        plat = platform_of(h)
        if not plat:
            continue
        hid = str(h["id"])
        dh = (dh_rows.get(hid) or {}) if plat == "macos" else {}
        det = details.get(hid) or {}
        cpu = parse_cpu(h.get("cpu_brand") or dh.get("cpu_brand"), today.year, current_gen)
        mkt = det.get("hardware_marketing_name") or ""
        ym = re.search(r"\b(20\d\d)\b", mkt)
        year = int(ym.group(1)) if ym else (cpu["year"] if cpu else None)
        seen = parse_ts(h.get("seen_time"))
        seen_days = days_between(seen, now) if seen else None
        uptime_days = (h.get("uptime") or 0) / 1e9 / 86400 if h.get("uptime") else None
        fetched = parse_ts(dh.get("last_fetched"))
        dh_fresh = bool(fetched and days_between(fetched, now) <= 1.5)
        pressured, severe = strain_today(dh.get("swap_pressure"), uptime_days) if dh_fresh else (False, False)

        days = strain.setdefault(hid, {}) if plat == "macos" else {}
        if dh_fresh:
            days[today.isoformat()] = [int(pressured), int(severe)]
        cutoff = (today - dt.timedelta(days=30)).isoformat()
        recent = {d: v for d, v in days.items() if d > cutoff}
        if plat == "macos":
            strain[hid] = {d: v for d, v in days.items() if d > (today - dt.timedelta(days=45)).isoformat()}

        batteries = det.get("batteries") or []
        fleet_batt = batteries[0].get("health") if batteries else None
        cycles = batteries[0].get("cycle_count") if batteries else None
        score = dh.get("battery_health_score") or None
        battery_service = score == "replace" or (fleet_batt or "").lower().startswith("service")
        mem = h.get("memory") or 0
        ram = round(mem / 2**30) if mem else None
        warranty = (det.get("vitals") or {}).get(WARRANTY_VITAL) or None
        os_version = h.get("os_version") or ""
        model = mkt or " ".join(x for x in (h.get("hardware_vendor") if plat != "macos" else "", h.get("hardware_model")) if x)
        m = {
            "id": h["id"], "name": host_name(h), "fleet": h.get("team_name") or "Unassigned", "p": plat,
            "model": model, "model_id": h.get("hardware_model") or "",
            "serial": h.get("hardware_serial") or "",
            "chip": cpu["label"] if cpu else ((h.get("cpu_brand") or "").strip() or "Unknown"),
            "chip_family": cpu["family"] if cpu else "Unknown",
            "cpu_year": cpu["year"] if cpu else None,
            "gens_behind": cpu["gens_behind"] if cpu else None,
            "old": bool(cpu and cpu["old"]),
            "year": year, "age": (today.year - year) if year else None,
            "ram": ram, "os": os_version,
            "windows10": plat == "windows" and "Windows 10" in os_version,
            "battery_pct": float(dh["battery_health_pct"]) if dh.get("battery_health_pct") else None,
            "battery_cycles": int(dh["battery_cycles"]) if (dh.get("battery_cycles") or "").isdigit() else cycles,
            "battery_score": score, "battery_fleet": fleet_batt, "battery_service": battery_service,
            "swap": dh.get("swap_pressure") if dh_fresh else None,
            "uptime_days": round(uptime_days, 1) if uptime_days is not None else None,
            "pressured_now": pressured,
            "days_reporting": len(recent),
            "days_pressured": sum(v[0] for v in recent.values()),
            "days_severe": sum(v[1] for v in recent.values()),
            "warranty": warranty,
            "warranty_days": (dt.date.fromisoformat(warranty) - today).days if warranty and re.match(r"\d{4}-\d\d-\d\d$", warranty) else None,
            "disk_free_pct": h.get("percent_disk_space_available"),
            "seen_days": round(seen_days, 1) if seen_days is not None else None,
            "has_health": dh_fresh,
        }
        if is_virtual(h):
            m["verdict"] = "virtual"
        elif seen_days is None or seen_days > STALE_DAYS:
            m["verdict"] = "stale"
        else:
            m["verdict"] = lifecycle_verdict(m)
        devices.append(m)

    # Hosts that are gone from Fleet stop accruing history.
    live = {str(m["id"]) for m in devices}
    for hid in list(strain):
        if hid not in live:
            del strain[hid]

    day = {}
    for m in devices:
        scored = m["verdict"] not in ("stale", "virtual")
        count_into(day, m["fleet"], m["p"], **{m["verdict"]: 1}, scored=int(scored), old=int(scored and m["old"]))
    days_collected = len({d for v in strain.values() for d in v})
    return {
        "generated_at": snap["generated_at"], "fleet_url": snap["fleet_url"],
        "history_since": hist["since"], "history_days": days_collected,
        "devices": devices, "current_gen": current_gen, "current_gen_source": "SOFA" if vendor(snap, "macos") else None,
        "old_cpu_years": OLD_CPU_YEARS,
        "stale_days": STALE_DAYS, "warranty_vital": WARRANTY_VITAL,
        "trend": save_trend(hist, today, day),
    }


# ---------------------------------------------------------------- software

def vendor_of(bid, name):
    parts = (bid or "").lower().split(".")
    if len(parts) < 2:
        return name
    tld = parts[0] in ("com", "org", "net", "io", "us", "de", "co", "app", "dev", "ch", "uk", "fr", "jp", "se", "nl", "at", "be", "ru")
    org = parts[1] if tld else parts[0]
    if org in WRAPPER_VENDORS or ".".join(parts[1:3]) in WRAPPER_VENDORS:
        return name
    # com.github.<org>.<app> names the GitHub org that publishes the app.
    if org == "github" and tld and len(parts) >= 4:
        org = parts[2]
    if org in VENDOR_NAMES:
        return VENDOR_NAMES[org]
    words = re.split(r"[-_]", org)
    return " ".join(w[:1].upper() + w[1:] for w in words if w)


def clean_vendor(v, name):
    """'Google LLC' -> 'Google', 'Microsoft Corporation' -> 'Microsoft'."""
    v = re.sub(r"[,.]?\s*\b(inc|incorporated|llc|ltd|limited|corp|corporation|gmbh|co|s\.a|b\.v|pty|plc|pbc)\b\.?", "", v or "", flags=re.I).strip(" ,.")
    if not v:
        return name
    return VENDOR_NAMES.get(v.lower().replace(" ", ""), v)


def keep_software_row(source, name, path, bundle_id):
    """Whether any page reads this software row. collect.py drops the rest, which is
    most of each host's inventory (packages, extensions, OS components)."""
    name = html.unescape(name)
    if source == "apps":
        return (path.startswith("/Applications/") and not bundle_id.startswith("com.apple.")) or name in AI_INVENTORY_APPS
    if source == "programs":
        return True
    if source in ("deb_packages", "rpm_packages"):
        return name in LINUX_DESKTOP_APPS
    return False


def tracked_apps(snap, hid, plat, need_path=True):
    """User-facing apps on one host: {key: (name, version, vendor, last_opened, bundle_id)}.
    need_path=False also counts Windows programs with no install folder, such as ones
    installed from an MSI (Chrome, Zoom), which have a version but no usage data."""
    out = {}
    for name, ver, source, bid, last, path, vendor in software_rows(snap, hid):
        name = html.unescape(name)
        if plat == "macos":
            if source != "apps" or not path.startswith("/Applications/") or path.count(".app") != 1:
                continue
            if bid.startswith("com.apple."):
                continue
            key, vend = bid or name, vendor_of(bid, name)
        elif plat == "windows":
            # Fleet matches Windows prefetch data to a program by its install
            # folder, so a program without one never gets a last-opened time.
            if source != "programs" or (need_path and not path) or WINDOWS_BUILTIN_RE.search(name):
                continue
            if re.search(r"microsoft", vendor or "", re.I) and not MICROSOFT_SEATS_RE.search(name):
                continue
            key, vend = "win:" + name, clean_vendor(vendor, name)
        else:
            if source not in ("deb_packages", "rpm_packages") or name not in LINUX_DESKTOP_APPS:
                continue
            key = "linux:" + name
            name, vend = LINUX_DESKTOP_APPS[name]
        prev = out.get(key)
        if prev is None or vcmp(ver, prev[1]) > 0:
            out[key] = (name, ver, vend, last, bid)
    return out


def app_kind(name, bid):
    b = (bid or "").lower()
    # Drive for desktop and Chrome install launchers that just open a web page.
    if ".shortcuts." in b or ".chrome.app." in b:
        return "support"
    if name.lower() in MANAGED_AGENTS:
        return "agent"
    if SUPPORT_RE.search(name):
        return "support"
    return "app"


def no_software_result(snap, hid):
    """A computer the tracked apps reports have no row for yet: its apps are unknown, not none."""
    return (snap.get("software_source") or {}).get("source") == "report" and hid not in snap["software"]


def build_software(snap, hist):
    now = parse_ts(snap["generated_at"])
    today = now.date()
    hist.setdefault("schema", 1)
    hist.setdefault("since", today.isoformat())
    hosts = {str(h["id"]): h for h in snap["hosts"]}
    def has_usage_data(hid, h):
        if no_software_result(snap, hid):
            return False
        # With Windows prefetch (SysMain) turned off, no program ever gets a
        # last-opened time, and every seat on the computer would look idle.
        if platform_of(h) != "windows":
            return True
        return any(r[2] == "programs" and r[4] for r in snap["software"].get(hid, []))

    active = [hid for hid, h in hosts.items()
              if platform_of(h) and not is_virtual(h) and is_active(h, now) and has_usage_data(hid, h)]

    apps = {}
    for hid in active:
        plat = platform_of(hosts[hid])
        for key, (name, ver, vend, last, bid) in tracked_apps(snap, hid, plat).items():
            a = apps.setdefault(key, {"key": key, "names": {}, "bid": bid, "vendor": vend, "p": plat, "hosts": []})
            a["names"][name] = a["names"].get(name, 0) + 1
            opened = parse_ts(last) if last else None
            ds = round(days_between(opened, now)) if opened else None
            a["hosts"].append([int(hid), ver, ds])

    rows = []
    for a in apps.values():
        name = max(a["names"], key=a["names"].get)
        rows.append({"key": a["key"], "name": name, "vendor": a["vendor"], "p": a["p"],
                     "kind": app_kind(name, a["bid"]), "h": sorted(a["hosts"], key=lambda x: (x[2] is not None, -(x[2] or 0)))})
    day = {}
    for r in rows:
        if r["kind"] != "app":
            continue
        for hid, _, ds in r["h"]:
            h = hosts[str(hid)]
            count_into(day, h.get("team_name") or "Unassigned", r["p"], seats=1, idle=int(ds is None or ds >= IDLE_DAYS))
    return {
        "generated_at": snap["generated_at"], "fleet_url": snap["fleet_url"],
        "hosts": host_map(hosts, active),
        "apps": sorted(rows, key=lambda r: -len(r["h"])),
        "idle_days": IDLE_DAYS, "min_installs": MIN_INSTALLS, "stale_days": STALE_DAYS,
        "trend": save_trend(hist, today, day),
    }


# ---------------------------------------------------------------- patch velocity

def windows_os(os_version):
    """('Windows 11 25H2', '10.0.26200.9457'), or None for Insider builds."""
    if re.search(r"insider|preview", os_version, re.I):
        return None
    m = re.search(r"(Windows \d+)\b.*?(\d\dH\d)?\s*(10\.0\.\d+\.\d+)", os_version)
    if not m:
        return None
    return (f"{m.group(1)} {m.group(2)}" if m.group(2) else m.group(1)), m.group(3)


def linux_os(os_version):
    """('Ubuntu 24.04', '24.04.5'): the point release within a distribution release."""
    m = re.match(r"(.+?)\s+(\d+(?:\.\d+)*)", os_version)
    if not m:
        return None
    name, ver = m.group(1), m.group(2)
    # Ubuntu-style versions are YY.MM, so the release is the first two parts.
    parts = ver.split(".")[:2] if re.search(r"ubuntu|pop|nixos", name, re.I) else ver.split(".")[:1]
    return f"{name} {'.'.join(parts)}", ver


# Windows program names often carry their version, architecture, locale, or install
# scope ("7-Zip 24.08 (x64)", "Zoom Workplace (64-bit)", "Microsoft 365 - en-us",
# "Microsoft Visual Studio Code (User)"), which would split one app into several titles.
WIN_NAME_SUFFIX_RE = re.compile(
    r"\s*\((?:\s*(?:x64|x86|x86_64|amd64|arm64|64-bit|32-bit|user|machine|[a-z]{2}-[a-z]{2})\s*)+\)"
    r"|\s+-\s+[a-z]{2}-[a-z]{2}\s*$"
    r"|(?<=[-_ ])(?:x64|x86|amd64|arm64)(?=[-_ ]|$)", re.I)
WIN_NAME_VERSION_RE = re.compile(r"\s*\bv?\d+(?:\.\d+)+\b")


def win_title_name(name):
    """'7-Zip 24.08 (x64)' -> '7-Zip': one title for every version and build of an app."""
    out = WIN_NAME_VERSION_RE.sub("", WIN_NAME_SUFFIX_RE.sub("", name)).strip(" -_")
    return out or name


def patch_titles(snap, hid, h):
    """{title key: (name, version, keys its patch policies match)} for one host: apps plus the OS."""
    out = {}
    plat = platform_of(h)
    if not plat:
        return out
    groups = {}
    for key, (name, ver, vend, last, bid) in tracked_apps(snap, hid, plat, need_path=False).items():
        if app_kind(name, bid) == "support":
            continue
        if plat == "linux" and key.removeprefix("linux:") not in LINUX_VENDOR_PACKAGES:
            continue
        if plat == "macos":
            out["app:" + key] = (name, ver, {"app:" + key})
        elif plat == "linux":
            out[key] = (name, ver, {key})
        elif ver:
            title = win_title_name(name)
            # Names that differ only in spacing are one app, like an MSI's own entry
            # ("OktaVerify-x64-7.2.3.0") next to "Okta Verify".
            groups.setdefault(re.sub(r"[^a-z0-9+]", "", title.lower()), []).append((title, ver, key))
    for entries in groups.values():
        title = max((e[0] for e in entries), key=lambda t: (t.count(" "), -len(t), t))
        ver = entries[0][1]
        for e in entries[1:]:
            if vcmp(e[1], ver) > 0:
                ver = e[1]
        out["win:" + title] = (title, ver, {e[2] for e in entries})
    osv = h.get("os_version") or ""
    if plat == "macos" and osv:
        out["os:macOS"] = ("macOS", osv.replace("macOS ", "").strip(), {"os:macOS"})
    elif plat == "windows" and (w := windows_os(osv)):
        # One title per Windows version, so a computer on an older release counts as behind.
        product = re.match(r"Windows \d+", w[0]).group(0)
        out["os:" + product] = (product, w[1], {"os:" + product})
    elif plat == "linux" and (lx := linux_os(osv)):
        out["os:" + lx[0]] = (*lx, {"os:" + lx[0]})
    return out


SQL_STRING = r"'((?:[^']|'')*)'"


def like_re(pattern):
    """A SQL LIKE pattern as a regex, case-insensitive like SQLite's LIKE."""
    return re.compile("".join(".*" if c == "%" else "." if c == "_" else re.escape(c) for c in pattern) + r"\Z", re.I | re.S)


def patch_policy_matcher(platform, query):
    """Which Patch velocity title a patch policy checks, as a test on title keys, or None.
    Fleet builds the policy's query from the app's bundle ID on macOS, and on Windows
    from its program name (=, LIKE, or IN, sometimes with NOT LIKE exclusions)."""
    unquote = lambda s: s.replace("''", "'")
    if "darwin" in platform:
        keys = {"app:" + unquote(b) for b in re.findall(r"\bbundle_identifier\s*=\s*" + SQL_STRING, query, re.I)}
        return (lambda key: key in keys) if keys else None
    if "windows" not in platform:
        return None
    # One test per name condition: name = '…', name IN ('…', …), or name LIKE '…'.
    tests = [lambda n, e=unquote(e): n == e for e in re.findall(r"\bname\s*=\s*" + SQL_STRING, query, re.I)]
    for group in re.findall(r"\bname\s+IN\s*\(\s*('(?:[^']|'')*'(?:\s*,\s*'(?:[^']|'')*')*)\s*\)", query, re.I):
        tests.append(lambda n, names={unquote(x) for x in re.findall(SQL_STRING, group)}: n in names)
    unlike = []
    for negated, s in re.findall(r"\bname\s+(NOT\s+)?LIKE\s+" + SQL_STRING, query, re.I):
        if negated:
            unlike.append(like_re(unquote(s)))
        else:
            tests.append(lambda n, r=like_re(unquote(s)): bool(r.match(n)))
    if not tests:
        return None
    # Name conditions joined by OR need any one to match; joined by AND, all of them.
    any_one = bool(re.search(r"\bOR\s*\(?\s*name\b", query, re.I))

    def match(key):
        if not key.startswith("win:"):
            return False
        name = key[4:]
        hit = any(t(name) for t in tests) if any_one else all(t(name) for t in tests)
        return hit and not any(r.match(name) for r in unlike)
    return match


# A patch policy passes once the app reaches the version in its query, the latest in
# Fleet's maintained-apps catalog. A few compare bundle_version, which isn't the
# version Fleet's inventory reports, so they don't set a bar.
PATCH_TARGET_RE = re.compile(r"version_compare\s*\(\s*(?:bundle_short_version|version)\s*,\s*" + SQL_STRING + r"\s*\)\s*<\s*0", re.I)


def patch_targets(snap, keys):
    """{title key: the newest version a patch policy for that app asks for}, from
    {title key: the keys its policies match, like each Windows program name it merges}."""
    out = {}
    for p in (snap.get("policies") or {}).values():
        query = p.get("query") or ""
        if not p.get("patch") or not (target := PATCH_TARGET_RE.search(query)):
            continue
        if not (match := patch_policy_matcher(p.get("platform") or "", query)):
            continue
        ver = target.group(1).replace("''", "'")
        for key, raws in keys.items():
            if any(match(r) for r in raws) and (key not in out or vcmp(ver, out[key]) > 0):
                out[key] = ver
    return out


def os_line(key, v):
    """The release an OS version belongs to: the major version on macOS ("27" in
    27.0.1), the build on Windows ("26200" in 10.0.26200.9711)."""
    if key == "os:macOS":
        return v.split(".")[0]
    parts = v.split(".")
    return parts[2] if key.startswith("os:Windows") and len(parts) > 2 else None


def os_bar(snap, key):
    """The vendor's newest release for an OS title, as (newest, {release: its latest},
    {release: its name}, source, {release: its hotpatch build}), or None without a vendor source."""
    if key == "os:macOS" and (mac := vendor(snap, "macos")):
        majors = mac["majors"]
        top = max(majors.values(), key=lambda r: vkey(r["latest"]))
        # A major Apple no longer updates has no latest to be patched to.
        return (top["latest"], {m: r["latest"] for m, r in majors.items() if r.get("supported", True)},
                {m: r["name"] for m, r in majors.items()}, "Apple", {})
    if key.startswith("os:Windows") and (win := vendor(snap, "windows")):
        product = key[3:] + " "
        builds = {t[len(product):]: b for t, b in win["releases"].items() if t.startswith(product)}
        hot = (win.get("hotpatch") or {}).items()
        if builds:
            return (max(builds.values(), key=vkey), {os_line(key, b): b for b in builds.values()},
                    {os_line(key, b): r for r, b in builds.items()}, "Microsoft",
                    {os_line(key, b): b for t, b in hot if t.startswith(product)})
    return None


def on_hotpatch(t, v):
    """Whether v is the month's hotpatch build for its release. An exact match: a build between
    the hotpatch and the monthly update, such as last month's optional preview, lacks the fixes."""
    hp = (t.get("hotpatch") or {}).get(os_line(t["key"], v))
    return bool(hp) and vcmp(v, hp) == 0


def update_name(month):
    """"October 2026" for Microsoft's "2026-Oct" release ID, or None."""
    m = re.match(r"(\d{4})-([A-Za-z]{3})", month or "")
    try:
        return dt.datetime.strptime(f"{m[1]}-{m[2]}", "%Y-%b").strftime("%B %Y") if m else None
    except ValueError:
        return None


def os_targets(snap):
    """{"fleet|windows": [deadline days, grace days]} for fleets with a Windows OS update deadline."""
    out = {}
    for f in snap.get("fleets") or []:
        wu = f.get("windows_updates") or {}
        if wu.get("deadline_days") is not None:
            out[f"{f['name']}|windows"] = [wu["deadline_days"], wu.get("grace_period_days") or 0]
    return out


def patch_policy_titles(snap):
    """{host id: test on title keys} for the patch policies that apply to each host."""
    info = snap.get("policies") or {}
    matchers = {pid: m for pid, p in info.items()
                if p.get("patch") and (m := patch_policy_matcher(p.get("platform") or "", p.get("query") or ""))}
    out = {}
    for hid, det in (snap.get("host_details") or {}).items():
        mine = [matchers[str(pid)] for pid, _ in det.get("policies") or [] if str(pid) in matchers]
        if mine:
            out[hid] = lambda key, mine=mine: any(m(key) for m in mine)
    return out


def queued_update(h, report):
    """The newest macOS update a Mac has queued to install on its own, as (version, build, type), or None.
    Software Update leaves an update's key in place after it installs, so only a version newer than
    the one the Mac runs counts. A Rapid Security Response keeps the version, so it's compared by build."""
    running = (h.get("os_version") or "").replace("macOS ", "").strip()
    best = None
    for r in (report or {}).get("rows") or []:
        ver, build, kind = r.get("target_version") or "", r.get("target_build") or "", r.get("update_type") or ""
        current = running or r.get("current_version") or ""
        c = vcmp(ver, current)
        if ver and (c > 0 or (c == 0 and kind == "rsr" and build != (r.get("current_build") or build))):
            if best is None or vcmp(ver, best[0]) > 0:
                best = (ver, build, kind)
    return best


def newest_release(vers, betas):
    """Highest version at least two hosts run, so a lone test build doesn't set the bar."""
    release = [v for v in vers if v not in betas] or list(vers)
    counts = {}
    for v in release:
        counts[v] = counts.get(v, 0) + 1
    shared = [v for v, c in counts.items() if c >= 2]
    return max(shared or release, key=vkey)


def migrate_patch_history(hist, since):
    """Older histories kept every update for 180 days as [key, from, to, host, first_seen, applied]
    and each host's versions as [version, date]. Convert them to the compact layout."""
    events = hist.get("events")
    if isinstance(events, list):
        grouped = {}
        for key, _frm, _to, hid, first_seen, applied in events:
            day = dt.date.fromisoformat(applied)
            lag = (day - dt.date.fromisoformat(first_seen)).days if first_seen else None
            grouped.setdefault(key, []).append([int(hid), (day - since).days, lag])
        hist["events"] = grouped
    for titles in (hist.get("hosts") or {}).values():
        for key, v in titles.items():
            if isinstance(v, list):
                titles[key] = v[0]
    # Each Windows release (25H2) was its own title. Merge them into one per Windows version.
    split = re.compile(r"os:Windows \d+ \d\dH\d")
    for key in [k for k in hist.get("versions") or {} if split.fullmatch(k)]:
        merged = key.rsplit(" ", 1)[0]
        hist["versions"].setdefault(merged, {}).update(hist["versions"].pop(key))
        if key in (hist.get("events") or {}):
            hist["events"].setdefault(merged, []).extend(hist["events"].pop(key))
        if (hist.get("names") or {}).pop(key, None) is not None:
            hist["names"][merged] = merged[3:]
    for titles in (hist.get("hosts") or {}).values():
        for key in [k for k in titles if split.fullmatch(k)]:
            titles[key.rsplit(" ", 1)[0]] = titles.pop(key)


def build_patch(snap, hist):
    now = parse_ts(snap["generated_at"])
    today = now.date()
    D = today.isoformat()
    hist.setdefault("schema", 1)
    hist.setdefault("since", D)
    since = dt.date.fromisoformat(hist["since"])
    migrate_patch_history(hist, since)
    versions = hist.setdefault("versions", {})
    names = hist.setdefault("names", {})
    state = hist.setdefault("hosts", {})
    # {title key: [[host id, day since history began, days after the version was first seen or None]]}
    events = hist.setdefault("events", {})
    today_i = (today - since).days
    hosts = {str(h["id"]): h for h in snap["hosts"]}
    # A title the history hasn't seen before starts as a baseline: its versions
    # weren't released today, so they aren't timed.
    known_titles = set(versions)

    # Macs on a beta build (one ending in a letter) count as current, but their updates
    # aren't timed and their version doesn't set the bar, even when a release shares it.
    os_health = snap.get("os_health") or {}
    beta_hosts = {hid for hid, r in os_health.items() if re.search(r"[a-z]$", r.get("os_build") or "")}
    betas = sorted({f"{os_health[hid].get('os_version')} ({os_health[hid].get('os_build')})" for hid in beta_hosts})

    # Vendor release dates replace first-seen dates, so OS updates are timed from the release.
    if mac := vendor(snap, "macos"):
        vs = versions.setdefault("os:macOS", {})
        vs.update(mac["releases"])
        vs.update({r["latest"]: r["released"] for r in mac["majors"].values() if r["released"]})
    if win := vendor(snap, "windows"):
        for release, build in [*win["releases"].items(), *(win.get("hotpatch") or {}).items()]:
            versions.setdefault("os:" + release.rsplit(" ", 1)[0], {})[build] = win["released"]

    current, match_keys = {}, {}
    for hid, h in hosts.items():
        if is_virtual(h):
            continue
        titles = patch_titles(snap, hid, h)
        current[hid] = titles
        prev_host = state.get(hid) or {}
        new_host = {}
        for key, (name, ver, raws) in titles.items():
            names[key] = name
            match_keys.setdefault(key, set()).update(raws)
            vs = versions.setdefault(key, {})
            beta = key == "os:macOS" and hid in beta_hosts
            if ver not in vs:
                vs[ver] = D if key in known_titles and not beta else None
            prev = prev_host.get(key)
            if prev is not None and prev != ver and vcmp(ver, prev) > 0 and not beta:
                first = vs.get(ver)
                lag = (today - dt.date.fromisoformat(first)).days if first else None
                events.setdefault(key, []).append([int(hid), today_i, lag])
            new_host[key] = ver
        if no_software_result(snap, hid):
            # Keep its app versions, so its next update is still timed from them.
            for key, ver in prev_host.items():
                new_host.setdefault(key, ver)
        state[hid] = new_host
    for hid in list(state):
        if hid not in current:
            del state[hid]

    # The page times updates from the last timed_days. Untimed updates only feed today's count.
    timed_days = min(PATCH_TIMED_DAYS, max(PATCH_MIN_DAYS, PATCH_HOST_DAYS // max(1, len(current))))
    first_day = today_i - timed_days
    for key in list(events):
        kept = [e for e in events[key] if e[1] == today_i or (e[2] is not None and e[1] >= first_day)]
        if kept:
            events[key] = kept
        else:
            del events[key]

    # Per-title installs on hosts that still check in, as [host, version], plus a 1
    # when a patch policy for that app applies to the host. The page aggregates these
    # (per fleet and platform) against each title's newest release: the vendor's for
    # macOS and Windows, the patch policy's for apps that have one, and otherwise the
    # highest version two computers run.
    active = [hid for hid in current if is_active(hosts[hid], now)]
    patched = patch_policy_titles(snap)
    by_title = {}
    for hid in active:
        covers = patched.get(hid)
        for key, (name, ver, raws) in current[hid].items():
            by_title.setdefault(key, []).append([int(hid), ver, 1] if covers and any(covers(r) for r in raws) else [int(hid), ver])
    targets = patch_targets(snap, {k: match_keys[k] for k in by_title})
    recent = (today - dt.timedelta(days=45)).isoformat()
    titles, index = [], {}
    for key, hv in sorted(by_title.items()):
        # OS titles are kept at any size so the page's OS versions panel counts every computer.
        if len(hv) < 2 and not key.startswith("os:"):
            continue
        t = {"key": key, "name": names.get(key, key), "type": "os" if key.startswith("os:") else "app",
             "p": platform_of(hosts[str(hv[0][0])]), "i": hv, "source": None}
        if bar := os_bar(snap, key):
            t["newest"], t["lines"], t["line_names"], t["source"], hot = bar
            if hot:
                t["hotpatch"] = hot
            if t["source"] == "Microsoft":
                # Windows OS update deadlines make each month's update mandatory but never move a
                # computer to a newer release, so each one is measured against its own release.
                t["per_release"] = True
                t["update"] = update_name(vendor(snap, "windows")["month"])
        elif key in targets:
            t["newest"], t["source"] = targets[key], "Fleet-maintained apps"
        else:
            release = [v for hid, v, *_ in hv if not (key == "os:macOS" and str(hid) in beta_hosts)]
            t["newest"] = newest_release(release or [e[1] for e in hv], set())
        t["newest_seen"] = versions.get(key, {}).get(t["newest"])
        # Newest last; vendors release several versions the same day.
        t["fresh"] = sorted([[v, seen] for v, seen in versions.get(key, {}).items() if seen and seen >= recent],
                            key=lambda x: (x[1], vkey(x[0])))
        index[key] = len(titles)
        titles.append(t)

    def fleet_of(hid):
        return hosts[str(hid)].get("team_name") or "Unassigned"

    # Timed updates as totals, not one row per update, so the page stays small on a
    # large fleet. Keys are "fleet|platform" so the page's filters can add them up;
    # lags are whole days, so the page's medians match a per-update list exactly.
    active_set = set(active)
    # OS updates are also counted on their own, since a fleet's OS update deadline sets their target.
    lags, os_lags, by_host, by_app = {}, {}, {}, {}
    for key, rows in events.items():
        ti = index.get(key)
        if ti is None:
            continue
        for hid, day_i, lag in rows:
            if lag is None or day_i < first_day or str(hid) not in active_set:
                continue
            fp = f"{fleet_of(hid)}|{titles[ti]['p']}"
            for tally in (lags, os_lags) if titles[ti]["type"] == "os" else (lags,):
                counts = tally.setdefault(fp, {})
                counts[lag] = counts.get(lag, 0) + 1
            bh = by_host.setdefault(str(hid), [0, 0])
            bh[0] += 1
            bh[1] += lag
            ba = by_app.setdefault(fp, {}).setdefault(ti, [0, 0, set()])
            ba[0] += 1
            ba[1] += lag
            ba[2].add(hid)

    day = {}
    for t in titles:
        if len(t["i"]) < MIN_INSTALLS:
            continue
        lines = t.get("lines") or {}
        for hid, v, *_ in t["i"]:
            # Patched: on the latest update for the release it runs, even when a newer release exists.
            latest = lines.get(os_line(t["key"], v)) if t["type"] == "os" else None
            hot = t["type"] == "os" and on_hotpatch(t, v)
            current_v = int(hot or vcmp(v, latest if t.get("per_release") and latest else t["newest"]) >= 0)
            if t["type"] == "app":
                count_into(day, fleet_of(hid), t["p"], app_installs=1, app_current=current_v)
            else:
                count_into(day, fleet_of(hid), t["p"], os_installs=1, os_current=current_v,
                           os_patched=int(hot or vcmp(v, latest) >= 0) if latest else current_v)
    for rows in events.values():
        for hid, day_i, _ in rows:
            if day_i == today_i and str(hid) in hosts:
                count_into(day, fleet_of(hid), platform_of(hosts[str(hid)]), updates=1)

    # macOS updates queued to install on their own. The history keeps the first day each Mac
    # was seen waiting on its version, so the page can tell a fresh download from a stuck one.
    reports = snap.get("dex") or {}
    queued_report = bool(((snap.get("report_info") or {}).get("mac_updates") or {}).get("found"))
    if queued_report:
        hist.setdefault("queued_since", D)
    waiting = hist.get("queued") or {}
    queued = {}
    for hid in active:
        h = hosts[hid]
        if platform_of(h) != "macos" or not (q := queued_update(h, (reports.get("mac_updates") or {}).get(hid))):
            continue
        prev = waiting.get(hid)
        first = prev[1] if prev and prev[0] == q[0] else D
        queued[hid] = [*q, first, (h.get("os_version") or "").replace("macOS ", "").strip()]
        count_into(day, fleet_of(hid), "macos", os_queued=1,
                   os_queued_stuck=int((today - dt.date.fromisoformat(first)).days >= QUEUED_STUCK_DAYS))
    hist["queued"] = {hid: [q[0], q[3]] for hid, q in queued.items()}
    return {
        "generated_at": snap["generated_at"], "fleet_url": snap["fleet_url"],
        "history_since": hist["since"], "sla_days": PATCH_SLA_DAYS, "stale_days": STALE_DAYS,
        "timed_days": timed_days, "min_installs": MIN_INSTALLS, "hosts": host_map(hosts, active),
        "titles": titles, "betas": betas,
        "lags": {fp: sorted(c.items()) for fp, c in lags.items()},
        "os_lags": {fp: sorted(c.items()) for fp, c in os_lags.items()},
        "os_targets": os_targets(snap),
        "by_host": by_host,
        "by_app": {fp: [[ti, n, total, len(hs)] for ti, (n, total, hs) in sorted(apps.items())] for fp, apps in by_app.items()},
        # {host id: [version, build, type, first day seen waiting, version it runs]}
        "queued": queued, "queued_report": queued_report, "queued_since": hist.get("queued_since"),
        "queued_stuck_days": QUEUED_STUCK_DAYS,
        "trend": save_trend(hist, today, day),
    }


# ---------------------------------------------------------------- AI governance

AI_WINDOWS = (7, 14, 30)
AI_APPS = {
    "claude-desktop": "Claude", "chatgpt": "ChatGPT", "ollama": "Ollama", "lm-studio": "LM Studio",
    "lm-studio-cli": "LM Studio", "jan": "Jan", "gpt4all": "GPT4All", "msty": "Msty", "anythingllm": "AnythingLLM",
    "comet": "Comet", "dia": "Dia", "perplexity": "Perplexity", "cursor": "Cursor", "windsurf": "Windsurf",
    "antigravity": "Antigravity", "trae": "Trae", "skydive": "ChatGPT Skydive",
}
AI_AGENTS = {
    "claude-code": "Claude Code", "gemini-cli": "Gemini CLI", "codex": "Codex", "aider": "Aider", "goose": "Goose",
    "opencode": "OpenCode", "cline": "Cline", "continue-cli": "Continue", "cursor-agent": "Cursor",
    "amazon-q": "Amazon Q", "grok": "Grok",
}
AI_PLUGINS = [
    ("github.copilot", "GitHub Copilot"), ("anthropic.claude-code", "Claude Code"), ("openai.chatgpt", "Codex"),
    ("saoudrizwan.claude-dev", "Cline"), ("rooveterinaryinc.roo-cline", "Roo Code"), ("kilocode.", "Kilo Code"),
    ("google.geminicodeassist", "Gemini Code Assist"), ("sourcegraph.cody", "Cody"), ("codeium.", "Windsurf"),
    ("tabnine.", "Tabnine"), ("supermaven.", "Supermaven"), ("amazonwebservices.amazon-q", "Amazon Q"),
    ("visualstudioexptteam.vscodeintellicode", "IntelliCode"), ("augment.", "Augment"), ("continue.", "Continue"),
]
AI_EXTENSIONS = {"Claude": "Claude", "Gemini in Chrome": "Gemini in Chrome", "ChatGPT": "ChatGPT",
                 "ChatGPT search": "ChatGPT", "Edge Copilot Bridge": "Microsoft Copilot"}
# Plugin display names that vary by editor (JetBrains vs VS Code) or edition.
AI_PLUGIN_NAMES = [
    (re.compile(r"^GitHub Copilot(?! for Azure)"), "GitHub Copilot"), (re.compile(r"^Claude Code"), "Claude Code"),
    (re.compile(r"^Codex\b"), "Codex"), (re.compile(r"\bMCP\b"), "MCP server extensions"),
]
# Live sockets name the process, not the product. Claude Code's native binary
# is named after its version (~/.local/share/claude/versions/2.1.300).
AI_SOCKETS = [
    (re.compile(r"claude/versions/|(^|[/\\])claude(\.exe)?$", re.I), "Claude Code"),
    (re.compile(r"Claude\.app|[/\\]Claude[/\\]|claude-desktop|^Claude( Helper.*)?$", re.I), "Claude"),
    (re.compile(r"copilot-language-server", re.I), "GitHub Copilot"),
    (re.compile(r"ollama", re.I), "Ollama"),
    (re.compile(r"lm.?studio|(^|[/\\])lms$", re.I), "LM Studio"),
    (re.compile(r"perplexity", re.I), "Perplexity"),
    (re.compile(r"(^|[/\\])codex(\.exe)?$|Codex\.app", re.I), "Codex"),
    (re.compile(r"Cursor\.app|(^|[/\\])cursor(-agent)?$|^Cursor( Helper.*)?$", re.I), "Cursor"),
    (re.compile(r"ChatGPT", re.I), "ChatGPT"),
    (re.compile(r"windsurf", re.I), "Windsurf"),
    (re.compile(r"gemini", re.I), "Gemini CLI"),
]
AI_SERVICES = {"ollama": "Ollama", "lm-studio": "LM Studio", "jan": "Jan"}
# Software inventory names whose last-opened time counts as using the product.
AI_INVENTORY_APPS = {
    "Claude": "Claude", "ChatGPT": "ChatGPT", "ChatGPT Atlas": "ChatGPT", "ChatGPT Classic": "ChatGPT",
    "Cursor": "Cursor", "Windsurf": "Windsurf", "LM Studio": "LM Studio", "Ollama": "Ollama",
    "Perplexity": "Perplexity", "Comet": "Comet", "Antigravity": "Antigravity", "Jan": "Jan", "Msty": "Msty",
    "GPT4All": "GPT4All", "AnythingLLM": "AnythingLLM", "Dia": "Dia", "Trae": "Trae",
}
AI_EDITORS = {"vscode": "VS Code", "vscode-insiders": "VS Code", "vscode-server": "VS Code", "code-server": "VS Code",
              "vscodium": "VSCodium", "cursor": "Cursor", "windsurf": "Windsurf", "trae": "Trae",
              "antigravity": "Antigravity", "antigravity-ide": "Antigravity", "zed": "Zed", "sublime": "Sublime Text",
              "neovim": "Neovim", "vim": "Vim", "emacs": "Emacs"}
AI_BROWSERS = {"chrome": "Chrome", "chrome-beta": "Chrome", "edge": "Edge", "brave": "Brave", "arc": "Arc",
               "opera": "Opera", "vivaldi": "Vivaldi", "chromium": "Chromium", "comet": "Comet", "dia": "Dia",
               "firefox": "Firefox", "zen": "Zen", "librewolf": "LibreWolf", "waterfox": "Waterfox"}
AI_MCP_CLIENTS = {"claude-desktop": "Claude", "claude-code": "Claude Code", "cursor": "Cursor", "windsurf": "Windsurf",
                  "vscode": "VS Code", "zed": "Zed", "cline": "Cline", "roo": "Roo Code", "continue": "Continue",
                  "jan": "Jan", "gemini": "Gemini CLI", "hermes": "Hermes", "openclaw": "OpenClaw", "grok": "Grok",
                  "codex": "Codex", "process": "Running, no config"}
AI_INSTRUCTION_TOOLS = {"claude": "CLAUDE.md", "codex": "AGENTS.md", "gemini": "GEMINI.md", "opencode": "OpenCode rules",
                        "cursor": "Cursor rules", "windsurf": "Windsurf rules", "cline": "Cline rules", "roo": "Roo rules",
                        "copilot": "Copilot instructions"}
# Row types that mean a product is installed, as opposed to configured or seen.
AI_INSTALL_TYPES = {"apps", "agents", "ide_plugins", "browser_extension"}
HOME_RE = re.compile(r"^(/Users/[^/]+|/home/[^/]+|/root|[A-Za-z]:\\Users\\[^\\]+)", re.I)

# The agent usage report repeats each host's last 30 days, so those days are
# recounted every run and only older days are final.
AI_USAGE_DAYS = 30
AI_USAGE_FIELDS = ("sessions", "prompts", "tool_calls", "input", "output", "cache_read", "cache_write")
# fleetd's ai_agent_sessions agents: (label, product on this page, every session
# of the product is in the table). Copilot's and Cursor's editors keep no
# transcripts the table reads, so no sessions there doesn't mean unused.
AI_SESSION_AGENTS = {
    "claude_code": ("Claude Code", "Claude Code", True), "codex_cli": ("Codex", "Codex", True),
    "gemini_cli": ("Gemini CLI", "Gemini CLI", True), "copilot_cli": ("Copilot CLI", "GitHub Copilot", False),
    "cursor": ("Cursor", "Cursor", False),
}
AI_CLOUD_SIGNINS = {"bedrock", "vertex", "vertex-ai", "foundry", "anthropic_aws", "anthropic_google_cloud",
                    "bedrock_mantle", "amazon-bedrock", "azure"}
# Identity providers can hold contractors or test users with personal addresses, so these
# never count as company domains unless DEX_COMPANY_DOMAINS names them.
PERSONAL_EMAIL_DOMAINS = {
    "gmail.com", "googlemail.com", "outlook.com", "hotmail.com", "live.com", "msn.com", "yahoo.com", "ymail.com",
    "rocketmail.com", "icloud.com", "me.com", "mac.com", "aol.com", "proton.me", "protonmail.com", "pm.me",
    "gmx.com", "gmx.net", "gmx.de", "web.de", "mail.com", "zoho.com", "yandex.com", "yandex.ru", "fastmail.com",
    "hey.com", "tutanota.com", "qq.com", "163.com", "126.com", "naver.com", "hotmail.co.uk", "yahoo.co.uk",
    "outlook.de", "hotmail.de", "hotmail.fr", "yahoo.fr", "orange.fr", "free.fr", "libero.it", "yahoo.co.jp",
}
AI_MODEL_VENDORS = [
    (re.compile(r"claude"), "Anthropic"), (re.compile(r"gpt|o\d|codex|chatgpt"), "OpenAI"),
    (re.compile(r"gemini|gemma"), "Google"), (re.compile(r"grok"), "xAI"), (re.compile(r"llama"), "Meta"),
    (re.compile(r"mistral|codestral|devstral|magistral"), "Mistral"), (re.compile(r"deepseek"), "DeepSeek"),
    (re.compile(r"qwen"), "Qwen"), (re.compile(r"kimi"), "Moonshot"), (re.compile(r"glm"), "Z.ai"),
]
AI_MODEL_WORDS = {"gpt": "GPT", "glm": "GLM", "oss": "OSS"}


def ai_slug(name):
    return re.sub(r"[^a-z0-9]+", "-", name.lower()).strip("-")


def ai_model(raw):
    """(key, name, vendor) for a model ID as an agent recorded it. Clouds and agents
    spell one model differently (us.anthropic.claude-sonnet-4-5-20250929-v1:0,
    claude-sonnet-4-5@20250929, claude-sonnet-4.5), so they share a key."""
    m = (raw or "").strip().lower().rsplit("/", 1)[-1].split("@")[0]
    m = re.sub(r"\[[^\]]*\]$", "", m)
    m = re.sub(r"^(?:[a-z]{2,6}\.)?(?:anthropic|openai|google|meta|amazon|mistral|deepseek|qwen)\.", "", m)
    m = re.sub(r"[\s_]+", "-", m)
    m = re.sub(r"-v\d+(?::\d+)?$", "", m)
    m = re.sub(r"-(?:20\d{6}|20\d\d-\d\d-\d\d|latest)$", "", m)
    m = re.sub(r"(?<=\d)\.(?=\d)", "-", m).strip("-")
    if not m:
        return "", "Not recorded", ""
    vendor = next((v for rx, v in AI_MODEL_VENDORS if rx.match(m)), "")
    if re.match(r"o\d", m):
        return m, m, vendor
    words = []
    for w in m.split("-"):
        if re.fullmatch(r"\d{1,2}", w) and words and re.fullmatch(r"[\d.]+", words[-1]):
            words[-1] += "." + w
        else:
            words.append(w)
    name = " ".join(AI_MODEL_WORDS.get(w, w[:1].upper() + w[1:]) for w in words)
    return m, re.sub(r"^GPT (?=\S)", "GPT-", name), vendor


def ai_signin(account, company):
    """How an agent signs in: company, personal, email (no company domain known),
    api_key, cloud, gateway, github, other, or none. account is "@domain" for an
    email, or the agent's sign-in method."""
    a = (account or "").strip().lower()
    if a.startswith("@"):
        return "company" if a[1:] in company else "personal" if company else "email"
    if not a:
        return "none"
    if a in ("github", "gateway"):
        return a
    if a in ("api key", "console") or re.search(r"api[-_ ]?key", a):
        return "api_key"
    if a in AI_CLOUD_SIGNINS or "bedrock" in a or "vertex" in a:
        return "cloud"
    return "other"


def ai_company_domains(snap):
    """Email domains that count as company sign-ins, where they came from, and the identity
    provider domains left out as personal: DEX_COMPANY_DOMAINS, or else the domains of the
    end users Fleet has from the identity provider, minus personal email providers."""
    env = [d.strip().lower().lstrip("@") for d in os.environ.get("DEX_COMPANY_DOMAINS", "").split(",") if d.strip()]
    if env:
        return set(env), "setting", set()
    found = {d for det in (snap.get("host_details") or {}).values() for d in det.get("idp_domains") or []}
    skipped = found & PERSONAL_EMAIL_DOMAINS
    found -= skipped
    return found, "idp" if found else "", skipped


def ai_usage(snap):
    """Each host's agent usage report rows: {"day", "agent", "model", "account", counts...}."""
    out = {}
    for hid, r in ((snap.get("dex") or {}).get("ai_usage") or {}).items():
        try:
            rows = json.loads(r.get("usage") or "[]")
        except ValueError:
            rows = []
        out[hid] = [u for u in rows if isinstance(u, dict)] if isinstance(rows, list) else []
    return out


def short_path(p):
    """Home-relative path, so usernames in paths aren't published."""
    return HOME_RE.sub("~", p or "")


def ai_detail(t):
    try:
        d = json.loads(t.get("detail") or "{}")
        return d if isinstance(d, dict) else {}
    except ValueError:
        return {}


def ai_product(t):
    typ, ident, name = t.get("type"), t.get("identifier") or "", t.get("name") or ""
    if typ == "apps":
        return AI_APPS.get(ident) or name or None
    if typ == "agents":
        return AI_AGENTS.get(name) or AI_AGENTS.get(ident) or None
    if typ == "ide_plugins":
        low = ident.lower()
        for prefix, product in AI_PLUGINS:
            if low.startswith(prefix):
                return product
        for rx, product in AI_PLUGIN_NAMES:
            if rx.search(name):
                return product
        return name if name and not name.startswith("%") else ident or None
    if typ == "browser_extension":
        return AI_EXTENSIONS.get(name, name) or None
    if typ == "sockets":
        if ident in AI_SERVICES:
            return AI_SERVICES[ident]
        for rx, product in AI_SOCKETS:
            if rx.search(t.get("path") or "") or rx.search(name):
                return product
    return None


def ai_surface(t, det):
    typ = t.get("type")
    if typ == "apps":
        return "Desktop app"
    if typ == "agents":
        return "Terminal"
    if typ == "ide_plugins":
        src = t.get("source") or ""
        return AI_EDITORS.get(src) or ("JetBrains IDEs" if det.get("editor_family") == "jetbrains" else src.title() or "Editor")
    if typ == "browser_extension":
        return AI_BROWSERS.get(t.get("source") or "", (t.get("source") or "Browser").title()) + " extension"
    return None


def mcp_name(t, det):
    name = (t.get("name") or t.get("identifier") or "").strip()
    if not name or len(name) > 60 or not re.fullmatch(r"[\w .@/:+=~-]+", name):
        cmd = os.path.basename((det.get("command") or "").replace("\\", "/")) or "unnamed"
        return f"{cmd} (inline script)"
    return name


def build_ai(snap, hist):
    now = parse_ts(snap["generated_at"])
    today = now.date()
    D = today.isoformat()
    hist.setdefault("schema", 1)
    hist.setdefault("since", D)
    live = hist.setdefault("live", {})
    first_seen = hist.setdefault("first_seen", {})
    # A tool that appears on the first run is the baseline, not a new tool.
    baseline = not first_seen
    ai = snap.get("ai_tools") or {}
    reports = ai.get("hosts") or {}
    hosts = {str(h["id"]): h for h in snap["hosts"]}
    ids = [hid for hid, h in hosts.items() if platform_of(h) and is_active(h, now)]

    products, mcp, instructions, findings, matchers = {}, {}, {}, [], {}

    def product_host(name, hid):
        p = products.setdefault(name, {"name": name, "h": {}})
        return p["h"].setdefault(hid, {"s": set(), "v": "", "live": False, "opened": None, "sess": None})

    for hid in ids:
        # Last-opened times from Fleet's software inventory (apps only).
        for sname, ver, source, bid, last, path, vendor in software_rows(snap, hid):
            prod = AI_INVENTORY_APPS.get(html.unescape(sname)) if source in ("apps", "programs") else None
            if prod and last and (opened := parse_ts(last)):
                e = product_host(prod, hid)
                d = days_between(opened, now)
                e["opened"] = d if e["opened"] is None else min(e["opened"], d)

        rep = reports.get(hid)
        if not rep:
            continue
        fetched = parse_ts(rep.get("last_fetched"))
        fresh = bool(fetched and days_between(fetched, now) <= 1.5)
        for t in rep.get("tools") or []:
            typ = t.get("type")
            det = ai_detail(t)
            flags = [f for f in (t.get("risk_flags") or "").split(",") if f]
            prod = ai_product(t)
            running = str(t.get("running") or "") == "1" or typ == "sockets"
            if prod:
                e = product_host(prod, hid)
                if (surface := ai_surface(t, det)):
                    e["s"].add(surface)
                if typ in AI_INSTALL_TYPES and t.get("version") and not e["v"]:
                    e["v"] = t["version"]
                if running and fresh:
                    e["live"] = True
                if typ in AI_INSTALL_TYPES:
                    field = "name" if typ == "agents" else "identifier"
                    if t.get(field):
                        matchers.setdefault(prod, set()).add((typ, field, t[field]))
            item = prod or ""
            if typ == "mcp_server":
                name = mcp_name(t, det)
                item = name
                m = mcp.setdefault(name, {"name": name, "transports": set(), "remote": set(), "commands": set(),
                                          "caps": set(), "h": {}})
                m["transports"].add(det.get("transport") or ("http" if t.get("location") == "remote" else "stdio"))
                if t.get("endpoint"):
                    from urllib.parse import urlparse
                    host = urlparse(t["endpoint"]).hostname
                    if host:
                        m["remote"].add(host)
                if det.get("command"):
                    m["commands"].add(os.path.basename(det["command"].replace("\\", "/")))
                m["caps"].update(c for c in (det.get("capabilities") or "").split(",") if c)
                client = AI_MCP_CLIENTS.get(t.get("source") or "", t.get("source") or "")
                eh = m["h"].setdefault(hid, {"clients": set(), "running": False, "flags": set()})
                eh["clients"].add(client)
                eh["running"] = eh["running"] or (det.get("source_type") in ("process", "both") and fresh)
                eh["flags"].update(flags)
            elif typ == "agent_instruction":
                tool = AI_INSTRUCTION_TOOLS.get(t.get("source") or "", t.get("source") or "Other")
                instructions.setdefault(tool, {}).setdefault(hid, 0)
                instructions[tool][hid] += 1
                item = short_path(t.get("path")) or t.get("name") or ""
            elif typ == "sockets":
                item = prod or t.get("name") or ""
            for flag in flags:
                where = short_path(t.get("path")) if typ == "mcp_server" else ""
                findings.append([int(hid), flag, typ, item, where])

    # Agent usage. The page gets totals per host, agent, model, sign-in, and
    # window (last 7, 7 to 14, 14 to 30 days); the trend gets totals per day.
    usage = ai_usage(snap)
    usage_info = (snap.get("report_info") or {}).get("ai_usage") or {}
    company, company_source, company_skipped = ai_company_domains(snap)
    details = snap.get("host_details") or {}
    first_day = today - dt.timedelta(days=AI_USAGE_DAYS - 1)
    on_page = set(ids)
    models, signins, agg, days = {}, {}, {}, {}
    for hid, rows in usage.items():
        h = hosts.get(hid)
        plat = platform_of(h) if h else None
        if not plat:
            continue
        key = f"{h.get('team_name') or 'Unassigned'}|{plat}"
        used = set()
        for u in rows:
            try:
                d = dt.date.fromisoformat(str(u.get("day")))
            except ValueError:
                continue
            n = [max(0, as_int(u.get(f)) or 0) for f in AI_USAGE_FIELDS]
            if not first_day <= d <= today or not n[0]:
                continue
            agent = str(u.get("agent") or "")
            mkey, mname, vendor = ai_model(u.get("model"))
            row = days.setdefault(d.isoformat(), {}).setdefault(key, {})
            for f, v in (("u_c", int(d not in used)), ("u_s", n[0]), ("u_p", n[1]), ("u_t", n[2]), ("u_in", n[3]),
                         ("u_out", n[4]), ("u_cr", n[5]), ("u_cw", n[6]), ("u_s:" + agent, n[0]), ("u_o:" + agent, n[4]),
                         ("u_ms:" + mkey, n[0]), ("u_mo:" + mkey, n[4])):
                if v:
                    row[f] = row.get(f, 0) + v
            used.add(d)
            if hid not in on_page:
                continue
            ago = (today - d).days
            if agent in AI_SESSION_AGENTS:
                e = product_host(AI_SESSION_AGENTS[agent][1], hid)
                e["sess"] = ago if e["sess"] is None else min(e["sess"], ago)
            m = models.setdefault(mkey, {"name": mname, "vendor": vendor, "ids": set(), "i": len(models)})
            m["ids"].add(str(u.get("model") or ""))
            s = signins.setdefault(str(u.get("account") or ""), len(signins))
            bucket = next((i for i, w in enumerate(AI_WINDOWS) if ago < w), len(AI_WINDOWS) - 1)
            a = agg.setdefault((int(hid), agent, m["i"], s, bucket), [0] * len(n))
            for i, v in enumerate(n):
                a[i] += v
    stored = hist.setdefault("usage", {})
    # Recount the days the report still covers, unless it's missing or hasn't
    # reached any computer yet, which would wipe them.
    if usage_info.get("found") and usage:
        hist.setdefault("usage_since", first_day.isoformat())
        stored = {d: v for d, v in stored.items() if d < first_day.isoformat()}
        stored.update(days)
        hist["usage"] = stored = trim_daily(stored, TREND_DAYS, today)

    # Live signals carry over day to day, so "active in the last 30 days" holds.
    cutoff = (today - dt.timedelta(days=35)).isoformat()
    for hid in list(live):
        if hid not in hosts:
            del live[hid]
    for name, p in products.items():
        for hid, e in p["h"].items():
            if e["live"]:
                live.setdefault(hid, {})[name] = D
    for hid in list(live):
        live[hid] = {k: v for k, v in live[hid].items() if v >= cutoff}
        if not live[hid]:
            del live[hid]

    def days_ago(name, hid, e):
        last = (live.get(hid) or {}).get(name)
        d_live = (today - dt.date.fromisoformat(last)).days if last else None
        opts = [x for x in (d_live, e["opened"], e["sess"]) if x is not None]
        return round(min(opts), 1) if opts else None

    out_products = []
    for name, p in sorted(products.items(), key=lambda kv: -len(kv[1]["h"])):
        key = "p:" + ai_slug(name)
        if key not in first_seen:
            first_seen[key] = None if baseline else D
        rows = []
        for hid, e in p["h"].items():
            rows.append([int(hid), sorted(e["s"]), days_ago(name, hid, e), e["v"]])
        out_products.append({"k": ai_slug(name), "name": name, "h": rows, "new": first_seen[key],
                             "m": sorted(matchers.get(name, set()))[:40]})

    out_mcp = []
    for name, m in sorted(mcp.items(), key=lambda kv: -len(kv[1]["h"])):
        key = "m:" + name
        if key not in first_seen:
            first_seen[key] = None if baseline else D
        out_mcp.append({"name": name, "transports": sorted(m["transports"]), "remote": sorted(m["remote"])[:5],
                        "commands": sorted(m["commands"])[:5], "caps": sorted(m["caps"]), "new": first_seen[key],
                        "h": [[int(hid), sorted(e["clients"]), int(e["running"]), sorted(e["flags"])]
                              for hid, e in m["h"].items()]})

    reported = {hid for hid in ids if hid in reports}
    day = {}
    flag_sev = {f: s for f, (s, _, _) in AI_RISKS.items()}
    by_host_sev = {}
    for hid, flag, *_ in findings:
        s = flag_sev.get(flag, "low")
        by_host_sev.setdefault(str(hid), {"high": 0, "medium": 0, "low": 0})[s] += 1
    for hid in ids:
        h = hosts[hid]
        f, plat = h.get("team_name") or "Unassigned", platform_of(h)
        mine = [(p, p["h"][hid]) for p in products.values() if hid in p["h"]]
        active_today = [p for p, e in mine if (d := days_ago(p["name"], hid, e)) is not None and d < 1]
        hs = by_host_sev.get(hid, {})
        count_into(day, f, plat, reported=int(hid in reported), ai=int(bool(mine)), act=int(bool(active_today)),
                   high=hs.get("high", 0), med=hs.get("medium", 0),
                   **{"a:" + ai_slug(p["name"]): 1 for p in active_today},
                   **{"i:" + ai_slug(p["name"]): 1 for p, _ in mine})

    trimmed = dict(sorted(first_seen.items()))
    hist["first_seen"] = trimmed
    # Usage days live apart from the trend, since the last 30 of them change.
    trend = {d: {k: dict(v) for k, v in by_key.items()} for d, by_key in save_trend(hist, today, day)}
    tool_days = sorted(trend)
    for d, by_key in stored.items():
        for k, v in by_key.items():
            trend.setdefault(d, {}).setdefault(k, {}).update(v)

    def host_row(hid):
        dept = (details.get(hid) or {}).get("department")
        return {**host_map(hosts, [hid])[hid], "r": int(hid in reported), **({"u": 1} if hid in usage else {}),
                **({"d": dept} if dept else {})}

    return {
        "generated_at": snap["generated_at"], "fleet_url": snap["fleet_url"], "history_since": hist["since"],
        "windows": AI_WINDOWS, "stale_days": STALE_DAYS,
        "source": {"report": ai.get("report"), "clipped": bool(ai.get("clipped")), "reported": len(reported),
                   "per_host": ai.get("per_host", 0)},
        "hosts": {hid: host_row(hid) for hid in ids},
        "products": out_products, "mcp": out_mcp, "findings": findings,
        "instructions": [{"tool": tool, "h": [[int(hid), n] for hid, n in hs.items()]}
                         for tool, hs in sorted(instructions.items(), key=lambda kv: -len(kv[1]))],
        "risks": {f: {"sev": s, "label": label, "about": about} for f, (s, label, about) in AI_RISKS.items()},
        "usage": {
            "found": bool(usage_info.get("found")), "clipped": bool(usage_info.get("clipped")),
            "since": hist.get("usage_since"), "through": (today - dt.timedelta(days=1)).isoformat(),
            "agents": {k: list(v) for k, v in AI_SESSION_AGENTS.items()},
            # [key, name, vendor, model IDs as recorded], indexed by rows[2]
            "models": [[k, m["name"], m["vendor"], sorted(m["ids"])[:20]]
                       for k, m in sorted(models.items(), key=lambda kv: kv[1]["i"])],
            # [account, sign-in type], indexed by rows[3]
            "signins": [[a, ai_signin(a, company)] for a, _ in sorted(signins.items(), key=lambda kv: kv[1])],
            "company": sorted(company), "company_source": company_source, "company_skipped": sorted(company_skipped),
            # [host, agent, model, sign-in, window, sessions, prompts, tool calls, input, output, cache read, cache write]
            "rows": [[*k, *v] for k, v in agg.items()],
        },
        "trend": [[d, trend[d]] for d in sorted(trend)], "tool_days": tool_days,
    }


AI_RISKS = {
    "skip_permissions_runtime": ("high", "Agent running with permission checks off",
                                 "An AI agent is running with a flag that approves every action on its own, such as --dangerously-skip-permissions, --yolo, or --full-auto. It can run commands and change files without asking."),
    "bypass_permissions": ("high", "Claude Code set to bypass permissions",
                           "Claude Code's settings make bypassPermissions the default, so every session skips approval prompts."),
    "plaintext_secret": ("high", "Credential stored in an MCP config",
                         "An MCP server's config sets an environment variable or header named like a credential (token, API key, password, authorization). Its value sits in the config file in plain text."),
    "injection_markers": ("high", "Instruction file with injection phrases",
                          "An agent instruction file contains phrases common in prompt-injection attacks, such as \"ignore previous instructions\", piping a download to a shell, or reading SSH keys."),
    "hidden_unicode": ("high", "Instruction file with hidden characters",
                       "An agent instruction file contains invisible Unicode characters, which can hide instructions from the people who review it."),
    "mcp_shell_exec": ("high", "MCP server that runs shell commands",
                       "The MCP server's name or launch command matches a server that can run shell commands on the computer."),
    "remote_fetch_exec": ("medium", "MCP server downloaded at every launch",
                          "The MCP server starts through a runner such as npx or uvx, which downloads code from a package registry and runs it each time."),
    "unpinned_dependency": ("medium", "MCP server package not pinned",
                            "The MCP server's package has no fixed version, or uses latest, so each new release runs without review."),
    "cleartext_endpoint": ("medium", "Remote MCP server over plain HTTP",
                           "The MCP server is reached over http://, so its traffic, including any credentials, isn't encrypted."),
    "auto_accept_edits": ("medium", "Claude Code set to accept edits",
                          "Claude Code's settings make acceptEdits the default, so its file changes apply without review."),
    "mcp_fs_write": ("medium", "MCP server that writes files",
                     "The MCP server's name or launch command matches a server that can write files on the computer."),
    "world_writable": ("medium", "Instruction file anyone can edit",
                       "Other user accounts on the computer can change this agent instruction file, and with it what the agent is told to do."),
    "sideloaded_unverified": ("medium", "Browser extension from outside the store",
                              "The extension wasn't installed from the browser's store, or isn't signed, so no store review covers it."),
    "broad_host_permissions": ("medium", "Browser extension that can read every site",
                               "The extension asks for access to all websites, so it can read and change pages you visit."),
    "world_readable_config": ("low", "MCP config other users can read",
                              "Other user accounts on the computer can read this MCP config file, including any credentials in it."),
}

# ---------------------------------------------------------------- connectivity

WIFI_WEAK = {"fair", "poor", "unusable"}
WEAK_DAYS = 3


def num(v):
    try:
        return float(v)
    except (TypeError, ValueError):
        return None


def fresh_row(row, now, days=1.5):
    t = parse_ts((row or {}).get("last_fetched"))
    return bool(t and days_between(t, now) <= days)


def build_connectivity(snap, hist):
    now = parse_ts(snap["generated_at"])
    today = now.date()
    D = today.isoformat()
    hist.setdefault("schema", 1)
    hist.setdefault("since", D)
    wifi_hist = hist.setdefault("wifi", {})
    dex = snap.get("dex") or {}
    wifi, vpn = dex.get("wifi") or {}, dex.get("vpn") or {}
    info = snap.get("report_info") or {}
    hosts = {str(h["id"]): h for h in snap["hosts"]}
    week_ago = (today - dt.timedelta(days=7)).isoformat()

    rows, day = [], {}
    for hid, h in hosts.items():
        plat = platform_of(h)
        if not plat:
            continue
        seen = parse_ts(h.get("seen_time"))
        age = days_between(seen, now) if seen else None
        w = wifi.get(hid) if plat == "macos" else None
        v = vpn.get(hid) if plat == "macos" else None
        rssi = num((w or {}).get("rssi"))
        # macOS reports 0 dBm when location access for Wi-Fi details is withheld.
        on_wifi = bool(w and fresh_row(w, now) and rssi not in (None, 0))
        quality = w.get("signal_quality") if on_wifi else None
        if on_wifi:
            wifi_hist.setdefault(hid, {})[D] = quality
        recent = {d: q for d, q in (wifi_hist.get(hid) or {}).items() if d > week_ago}
        path = v.get("network_confidence") if v and fresh_row(v, now) else None
        r = {
            "id": int(hid), "n": host_name(h), "f": h.get("team_name") or "Unassigned", "p": plat,
            "virtual": is_virtual(h), "age": round(age, 3) if age is not None else None,
            "rssi": rssi if on_wifi else None, "snr": num(w.get("snr_db")) if on_wifi else None,
            "rate": num(w.get("transmit_rate")) if on_wifi else None,
            "band": w.get("wifi_band") if on_wifi else None, "quality": quality,
            "score": w.get("dex_wifi_score") if on_wifi else None,
            "weak_days": sum(1 for q in recent.values() if q in WIFI_WEAK), "wifi_days": len(recent),
            "path": path, "tunnels": int(num(v.get("vpn_tunnels_active")) or 0) if path else None,
        }
        rows.append(r)
        count_into(day, r["f"], plat, computers=1, fresh1h=int(age is not None and age <= 1 / 24),
                   fresh24=int(age is not None and age <= 1), stale7=int(age is None or age > 7),
                   wifi=int(on_wifi), weak=int(quality in WIFI_WEAK), persistent=int(r["weak_days"] >= WEAK_DAYS),
                   tunnel=int(path == "tunnel_active"), direct=int(path == "direct_connected"),
                   offline=int(path == "disconnected"))

    cutoff = (today - dt.timedelta(days=30)).isoformat()
    for hid in list(wifi_hist):
        kept = {d: q for d, q in wifi_hist[hid].items() if d >= cutoff}
        if hid in hosts and kept:
            wifi_hist[hid] = kept
        else:
            del wifi_hist[hid]
    return {
        "generated_at": snap["generated_at"], "fleet_url": snap["fleet_url"], "history_since": hist["since"],
        "stale_days": STALE_DAYS, "weak_days": WEAK_DAYS, "rows": rows,
        "reports": {k: bool((info.get(k) or {}).get("found")) for k in ("wifi", "vpn")},
        "trend": save_trend(hist, today, day),
    }


# ---------------------------------------------------------------- analytics

# (key, label, domain, platforms). Platforms None means every computer.
ANALYTICS_SOURCES = [
    ("checkin", "Fleet check-in", "Fleet agent", None),
    ("details", "Host details", "Hardware and health", None),
    ("software", "Software inventory", "Software", None),
    ("policies", "Policies", "Security", None),
    ("device_health", "Device health report", "Hardware and health", {"macos"}),
    ("os_health", "OS health report", "Hardware and health", {"macos"}),
    ("ai_tools", "AI tools report", "Software", None),
    ("wifi", "Wi-Fi report", "Network", {"macos"}),
    ("vpn", "VPN gate report", "Network", {"macos"}),
    ("mac_posture", "macOS security posture report", "Security", {"macos"}),
    ("win_security", "Windows Security Center report", "Security", {"windows"}),
    ("win_secure_boot", "Secure Boot report", "Security", {"windows"}),
    ("win_tpm", "TPM report", "Security", {"windows"}),
]
HOST_TIMESTAMPS = {"checkin": "seen_time", "details": "detail_updated_at", "software": "software_updated_at",
                   "policies": "policy_updated_at"}
FRESH_DAYS = 7
UPTIME_OVERDUE_DAYS = 30


def posture(plat, h, dex, hid):
    """Security controls for one computer: True, False, or None when nothing reported."""
    def flag(v):
        return None if v is None else str(v).strip() not in ("", "0", "None")
    c = {"disk": h.get("disk_encryption_enabled")}
    if plat == "macos":
        r = (dex.get("mac_posture") or {}).get(hid)
        for k in ("firewall", "gatekeeper", "sip"):
            # The report selects 1 or nothing, so a reported row with no value means off.
            c[k] = (flag(r.get(k)) or False) if r else None
    elif plat == "windows":
        sc = (dex.get("win_security") or {}).get(hid)
        sb = (dex.get("win_secure_boot") or {}).get(hid)
        tpm = (dex.get("win_tpm") or {}).get(hid)
        c["firewall"] = (sc.get("firewall") == "Good") if sc else None
        c["antivirus"] = (sc.get("antivirus") == "Good") if sc else None
        c["secure_boot"] = flag(sb.get("secure_boot_enabled")) if sb else None
        c["tpm"] = (tpm.get("tpm_status") == "active") if tpm else None
    return {k: (None if v is None else int(bool(v))) for k, v in c.items()}


def build_analytics(snap, hist):
    now = parse_ts(snap["generated_at"])
    today = now.date()
    hist.setdefault("schema", 1)
    hist.setdefault("since", today.isoformat())
    dex = dict(snap.get("dex") or {})
    dex["device_health"], dex["os_health"] = snap.get("device_health") or {}, snap.get("os_health") or {}
    ai = (snap.get("ai_tools") or {}).get("hosts") or {}
    info = dict(snap.get("report_info") or {})
    info["ai_tools"] = {"found": bool((snap.get("ai_tools") or {}).get("report")),
                        "clipped": bool((snap.get("ai_tools") or {}).get("clipped"))}
    hosts = {str(h["id"]): h for h in snap["hosts"]}
    ids = [hid for hid, h in hosts.items() if platform_of(h) and is_active(h, now)]

    def found(key):
        """Fleet's own timestamps always exist; a report counts only once someone adds it."""
        return key in HOST_TIMESTAMPS or bool((info.get(key) or {}).get("found"))

    vers = {"orbit": [], "osquery": [], "desktop": []}
    for hid in ids:
        h = hosts[hid]
        for k, field in (("orbit", "orbit_version"), ("osquery", "osquery_version"), ("desktop", "fleet_desktop_version")):
            if h.get(field):
                vers[k].append(h[field])
    stable = vendor(snap, "fleetd") or {}
    newest = {k: stable.get(k) or (newest_release(v, set()) if v else None) for k, v in vers.items()}

    out, day = {}, {}
    for hid in ids:
        h = hosts[hid]
        plat = platform_of(h)
        ages = {}
        for key, _, _, plats in ANALYTICS_SOURCES:
            if plats and plat not in plats:
                continue
            if key in HOST_TIMESTAMPS:
                t = parse_ts(h.get(HOST_TIMESTAMPS[key]))
            elif key == "ai_tools":
                t = parse_ts((ai.get(hid) or {}).get("last_fetched"))
            else:
                t = parse_ts(((dex.get(key) or {}).get(hid) or {}).get("last_fetched"))
            ages[key] = round(days_between(t, now), 2) if t else None
        controls = posture(plat, h, dex, hid)
        v = [h.get("orbit_version") or "", h.get("osquery_version") or "", h.get("fleet_desktop_version") or ""]
        current = bool(newest["orbit"] and v[0] and vcmp(v[0], newest["orbit"]) >= 0)
        up = round((h.get("uptime") or 0) / 1e9 / 86400, 1) if h.get("uptime") else None
        out[hid] = {"n": host_name(h), "f": h.get("team_name") or "Unassigned", "p": plat, "virtual": is_virtual(h),
                    "s": ages, "c": controls, "v": v, "up": up, "fp": h.get("failing_policies"), "mdm": h.get("mdm_status")}
        all_fresh = all(a is not None and a <= FRESH_DAYS for k, a in ages.items() if found(k))
        count_into(day, out[hid]["f"], plat, computers=1, all_fresh=int(all_fresh),
                   disk_known=int(controls["disk"] is not None), disk_on=int(controls["disk"] == 1),
                   agent_current=int(current), failing=int((h.get("failing_policies") or 0) > 0))
    return {
        "generated_at": snap["generated_at"], "fleet_url": snap["fleet_url"], "history_since": hist["since"],
        "stale_days": STALE_DAYS, "fresh_days": FRESH_DAYS, "uptime_overdue": UPTIME_OVERDUE_DAYS,
        "sources": [{"key": k, "label": label, "domain": domain, "platforms": sorted(plats) if plats else None,
                     "found": found(k), "clipped": bool((info.get(k) or {}).get("clipped"))}
                    for k, label, domain, plats in ANALYTICS_SOURCES],
        "hosts": out, "newest": newest, "newest_source": "stable" if stable else None, "trend": save_trend(hist, today, day),
    }

# ---------------------------------------------------------------- sustainability

# Grams of CO2 per kWh of electricity generated, latest year per country (2025
# for most). Source: Ember, via Our World in Data's "Carbon intensity of
# electricity generation" (CC BY 4.0). Keyed by the ISO country code Fleet's
# GeoIP lookup returns.
GRID_INTENSITY = {
    "AE": 468, "AF": 131, "AG": 595, "AL": 25, "AM": 212, "AO": 185, "AR": 346, "AS": 611, "AT": 117, "AU": 525,
    "AW": 550, "AZ": 632, "BA": 571, "BB": 595, "BD": 696, "BE": 150, "BF": 562, "BG": 276, "BH": 902, "BI": 184,
    "BJ": 584, "BM": 639, "BN": 892, "BO": 481, "BR": 110, "BS": 653, "BT": 24, "BW": 851, "BY": 309, "BZ": 170,
    "CA": 191, "CD": 28, "CG": 716, "CH": 39, "CI": 405, "CK": 250, "CL": 289, "CM": 226, "CN": 525, "CO": 187,
    "CR": 24, "CU": 643, "CV": 462, "CY": 489, "CZ": 401, "DE": 330, "DJ": 450, "DK": 114, "DM": 600, "DO": 537,
    "DZ": 633, "EC": 159, "EE": 319, "EG": 563, "EH": 667, "ER": 578, "ES": 154, "ET": 23, "FI": 57, "FJ": 278,
    "FK": 1000, "FO": 347, "FR": 41, "GA": 523, "GB": 217, "GD": 667, "GE": 146, "GF": 245, "GH": 469, "GI": 591,
    "GL": 150, "GM": 667, "GN": 181, "GP": 497, "GQ": 644, "GR": 315, "GT": 301, "GU": 608, "GW": 625, "GY": 645,
    "HK": 675, "HN": 322, "HR": 159, "HT": 535, "HU": 163, "ID": 680, "IE": 257, "IL": 493, "IN": 670, "IQ": 683,
    "IR": 660, "IS": 28, "IT": 285, "JM": 563, "JO": 530, "JP": 477, "KE": 95, "KG": 153, "KH": 499, "KI": 500,
    "KM": 643, "KN": 609, "KP": 341, "KR": 417, "KW": 635, "KY": 634, "KZ": 805, "LA": 232, "LB": 390, "LC": 650,
    "LK": 329, "LR": 316, "LS": 21, "LT": 138, "LU": 123, "LV": 139, "LY": 827, "MA": 596, "MD": 633, "ME": 264,
    "MG": 432, "MK": 441, "ML": 539, "MM": 503, "MN": 816, "MO": 474, "MQ": 530, "MR": 512, "MS": 1000, "MT": 484,
    "MU": 642, "MV": 612, "MW": 55, "MX": 474, "MY": 602, "MZ": 129, "NA": 49, "NC": 561, "NE": 674, "NG": 456,
    "NI": 301, "NL": 254, "NO": 28, "NP": 24, "NR": 600, "NZ": 93, "OM": 544, "PA": 221, "PE": 238, "PF": 431,
    "PG": 514, "PH": 588, "PK": 347, "PL": 589, "PM": 600, "PR": 655, "PS": 414, "PT": 128, "PY": 25, "QA": 582,
    "RE": 394, "RO": 251, "RS": 696, "RU": 450, "RW": 354, "SA": 692, "SB": 636, "SC": 556, "SD": 154, "SE": 35,
    "SG": 497, "SH": 1000, "SI": 183, "SK": 95, "SL": 48, "SN": 540, "SO": 512, "SR": 322, "SS": 643, "ST": 556,
    "SV": 139, "SY": 706, "SZ": 131, "TC": 630, "TD": 622, "TG": 423, "TH": 546, "TJ": 73, "TL": 667, "TM": 1306,
    "TN": 560, "TO": 571, "TR": 475, "TT": 682, "TW": 633, "TZ": 345, "UA": 250, "UG": 59, "US": 384, "UY": 80,
    "UZ": 1000, "VC": 600, "VE": 86, "VG": 647, "VI": 632, "VN": 461, "VU": 500, "WS": 375, "XK": 901, "YE": 592,
    "ZA": 699, "ZM": 120, "ZW": 384
}
GRID_SOURCE = "Ember via Our World in Data (CC BY 4.0), latest year per country"
# Used for computers with no GeoIP country. Unset, it falls back to the most
# common country in the fleet.
DEFAULT_GRID = os.environ.get("DEX_GRID_INTENSITY", "")
HOST_KWH_DAYS = 35
SPOT_DAYS = 30
NEVER_SLEPT_DAYS = 7
LONG_DISPLAY_MIN = 30
# A reading this far above any Mac's draw means a bad counter, not real use.
MAX_PLAUSIBLE_WATTS = 1000
# Processes in pmset's "sleep prevented by" list that are macOS itself.
MAC_SYSTEM_BLOCKERS = {
    "powerd", "dasd", "coreaudiod", "bluetoothd", "sharingd", "useractivityd", "backupd", "mds", "mds_stores",
    "WindowServer", "runningboardd", "apsd", "cloudd", "nsurlsessiond", "softwareupdated", "locationd", "airportd",
    "mDNSResponder", "configd", "UserEventAgent", "symptomsd", "rapportd", "ControlCenter", "audiomxd",
    "com.apple.audio.coreaudiod", "kernel_task", "launchd", "AirPlayXPCHelper", "screensharingd",
}


def as_int(v):
    try:
        return int(float(str(v).strip()))
    except (TypeError, ValueError):
        return None


def prevented_by(text):
    """Process names from pmset's "1 (sleep prevented by a, b)"."""
    m = re.search(r"prevented by ([^)]*)\)", text or "")
    return sorted({p.strip() for p in m.group(1).split(",") if p.strip()}) if m else []


def gnome_value(v):
    """dconf prints GVariant text: "'nothing'\\n" or "3600\\n". Empty means the default."""
    v = (v or "").strip()
    return v.strip("'") if v else None


def split_days(start, end, kwh, hours):
    """Spread kWh and hours evenly over the UTC days between two readings."""
    out = {}
    if end <= start:
        return {end.date().isoformat(): (kwh, hours)}
    total = (end - start).total_seconds()
    t = start
    while t < end:
        nxt = min(end, dt.datetime.combine(t.date() + dt.timedelta(days=1), dt.time(), tzinfo=dt.timezone.utc))
        share = (nxt - t).total_seconds() / total
        out[t.date().isoformat()] = (kwh * share, hours * share)
        t = nxt
    return out


def add_spot(hist, hid, t, watts, today):
    """Keep one running average per host per day for single power readings."""
    if watts is None or watts <= 0 or watts > MAX_PLAUSIBLE_WATTS:
        return
    seen = hist.setdefault("spot_seen", {})
    stamp = t.isoformat() if t else today.isoformat()
    if seen.get(hid) == stamp:
        return
    seen[hid] = stamp
    day = hist.setdefault("spot", {}).setdefault(hid, {}).setdefault(today.isoformat(), [0.0, 0])
    day[0] = round(day[0] + watts, 3)
    day[1] += 1


def energy_reading(hist, hid, row):
    """Turn a new Mac energy counter reading into kWh per UTC day.

    The counter is millijoules since boot. Time comes from the host's own
    uptime, because Fleet can receive a result long after the host recorded it.
    """
    e, up, t = as_int(row.get("energy_mj")), as_int(row.get("uptime_s")), parse_ts(row.get("last_fetched"))
    if e is None or up is None or up <= 0 or t is None:
        return {}
    store = hist.setdefault("energy", {})
    last = store.get(hid)
    if last and t.timestamp() <= last["t"]:
        return {}
    store[hid] = {"e": e, "up": up, "t": t.timestamp()}
    if not last:
        return {}
    if up >= last["up"] and e >= last["e"]:
        joules, secs = (e - last["e"]) / 1000, up - last["up"]
    else:
        # Rebooted since the last reading. Count the energy since boot, minus
        # any stretch the last reading already covered.
        joules, secs = e / 1000, up
        overlap = last["t"] - (t.timestamp() - up)
        if overlap > 600:
            joules *= max(0.0, 1 - overlap / up)
            secs = max(0, up - overlap)
    if secs <= 0 or joules < 0 or joules / secs > MAX_PLAUSIBLE_WATTS:
        return {}
    return split_days(t - dt.timedelta(seconds=secs), t, joules / 3.6e6, secs / 3600)


def battery_status(det, dh):
    batts = det.get("batteries") or []
    pct = num((dh or {}).get("battery_health_pct"))
    cycles = as_int((dh or {}).get("battery_cycles"))
    if cycles is None and batts:
        cycles = batts[0].get("cycle_count")
    if not batts and pct is None:
        return None
    health = (batts[0].get("health") or "") if batts else ""
    if health.lower().startswith("service") or (pct is not None and pct < 80) or (cycles or 0) >= 1000:
        status = "service"
    elif pct is not None and pct < 90:
        status = "worn"
    else:
        status = "normal"
    return {"status": status, "pct": pct, "cycles": cycles}


def build_sustainability(snap, hist):
    now = parse_ts(snap["generated_at"])
    today = now.date()
    hist.setdefault("schema", 1)
    hist.setdefault("since", today.isoformat())
    dex = snap.get("dex") or {}
    details = snap.get("host_details") or {}
    info = snap.get("report_info") or {}
    hosts = {str(h["id"]): h for h in snap["hosts"]}
    ids = [hid for hid, h in hosts.items() if platform_of(h) and not is_virtual(h)]

    countries = [(details.get(hid) or {}).get("country") for hid in ids]
    known = [c for c in countries if c in GRID_INTENSITY]
    if num(DEFAULT_GRID):
        fallback, fallback_from = num(DEFAULT_GRID), "DEX_GRID_INTENSITY"
    elif known:
        common = max(set(known), key=known.count)
        fallback, fallback_from = GRID_INTENSITY[common], common
    else:
        fallback, fallback_from = None, None

    host_kwh = hist.setdefault("host_kwh", {})
    kwh_day = hist.setdefault("kwh_day", {})
    rows, day = [], {}
    for hid in ids:
        h, det = hosts[hid], details.get(hid) or {}
        plat, fleet_name = platform_of(h), h.get("team_name") or "Unassigned"
        key = f"{fleet_name}|{plat}"
        country = det.get("country") or ""
        grid = GRID_INTENSITY.get(country) or fallback
        up_days = round(h["uptime"] / 1e9 / 86400, 1) if h.get("uptime") else None
        r = {"id": int(hid), "n": host_name(h), "f": fleet_name, "p": plat,
             "model": det.get("hardware_marketing_name") or h.get("hardware_model") or "Unknown",
             "country": country, "grid": grid, "grid_known": country in GRID_INTENSITY, "up": up_days,
             "kind": None, "measured": False, "avg_boot_w": None, "now_w": None, "spot_w": None, "spot_n": 0,
             "sleep_off": None, "display_long": None, "never_slept": None, "fast_startup": None, "womp": None,
             "sleep_ac": None, "display_ac": None, "apps": [], "system": [],
             "battery": battery_status(det, (snap.get("device_health") or {}).get(hid))}

        if plat == "macos":
            er, sr = (dex.get("mac_energy") or {}).get(hid), (dex.get("mac_sleep") or {}).get(hid)
            laptop = "macbook" in r["model"].lower() or bool(er and er.get("power_source"))
            r["kind"] = "laptop" if laptop else "desktop"
            if er:
                r["now_w"] = num(er.get("system_watts"))
                e, up = as_int(er.get("energy_mj")), as_int(er.get("uptime_s"))
                if e is not None and up:
                    r["measured"] = True
                    r["avg_boot_w"] = round(e / 1000 / up, 2)
                    for d, (kwh, hours) in energy_reading(hist, hid, er).items():
                        slot = host_kwh.setdefault(hid, {}).setdefault(d, [0.0, 0.0])
                        slot[0], slot[1] = round(slot[0] + kwh, 6), round(slot[1] + hours, 4)
                        agg = kwh_day.setdefault(d, {}).setdefault(key, [0.0, 0.0])
                        agg[0] = round(agg[0] + kwh, 6)
                        agg[1] = round(agg[1] + kwh * (grid or 0), 3)
                else:
                    # No energy counter: keep PSTR as a single reading, never as kWh.
                    add_spot(hist, hid, parse_ts(er.get("last_fetched")), r["now_w"], today)
            if sr:
                ac_sleep, ac_display = as_int(sr.get("ac_sleep")), as_int(sr.get("ac_displaysleep"))
                count = as_int(sr.get("sleep_count"))
                r["sleep_ac"], r["display_ac"] = ac_sleep, ac_display
                r["sleep_off"] = None if ac_sleep is None else int(ac_sleep == 0)
                r["display_long"] = None if ac_display is None else int(ac_display == 0 or ac_display > LONG_DISPLAY_MIN)
                r["never_slept"] = None if count is None or up_days is None else int(count == 0 and up_days >= NEVER_SLEPT_DAYS)
                r["womp"] = None if as_int(sr.get("ac_womp")) is None else int(as_int(sr.get("ac_womp")) == 1)
                blockers = set(prevented_by(sr.get("sleep_now"))) | set(prevented_by(sr.get("displaysleep_now")))
                r["apps"] = sorted(b for b in blockers if b not in MAC_SYSTEM_BLOCKERS)
                r["system"] = sorted(b for b in blockers if b in MAC_SYSTEM_BLOCKERS)

        elif plat == "windows":
            wr = (dex.get("win_power") or {}).get(hid)
            r["kind"] = "laptop" if (det.get("batteries") or (wr and wr.get("power_source"))) else "desktop"
            if wr:
                if (wr.get("power_source") or "") != "AC Power":
                    add_spot(hist, hid, parse_ts(wr.get("last_fetched")), num(wr.get("discharge_watts")), today)
                sleep_s, display_s = as_int(wr.get("sleep_ac_s")), as_int(wr.get("display_ac_s"))
                r["sleep_ac"] = None if sleep_s is None else round(sleep_s / 60)
                r["display_ac"] = None if display_s is None else round(display_s / 60)
                r["sleep_off"] = None if sleep_s is None else int(sleep_s == 0)
                r["display_long"] = None if display_s is None else int(display_s == 0 or display_s > LONG_DISPLAY_MIN * 60)
                sleeps = as_int(wr.get("sleeps_30d"))
                r["never_slept"] = None if sleeps is None else int(sleeps == 0)
                r["fast_startup"] = None if as_int(wr.get("fast_startup")) is None else int(as_int(wr.get("fast_startup")) == 1)

        else:
            lr = (dex.get("lin_power") or {}).get(hid)
            if lr:
                desktop = (lr.get("graphical") or "") == "active"
                r["kind"] = "laptop" if (as_int(lr.get("batteries")) or 0) > 0 else "desktop" if desktop else "server"
                try:
                    names, power = json.loads(lr.get("hwmon_names") or "{}"), json.loads(lr.get("hwmon_power") or "{}")
                except ValueError:
                    names, power = {}, {}
                amd = [num(v) for p, v in power.items() if names.get(p.rsplit("/", 1)[0] + "/name") == "amdgpu"]
                if amd and amd[0]:
                    add_spot(hist, hid, parse_ts(lr.get("last_fetched")), amd[0] / 1e6, today)
                gnome = gnome_value(lr.get("gnome_sleep_ac_type"))
                masked = "masked" in ((lr.get("sleep_target") or ""), (lr.get("suspend_target") or ""))
                if r["kind"] != "server":
                    r["sleep_off"] = int(masked or gnome == "nothing")
                    timeout = as_int(gnome_value(lr.get("gnome_sleep_ac_timeout")))
                    r["sleep_ac"] = 0 if r["sleep_off"] else (round(timeout / 60) if timeout else None)
            else:
                r["kind"] = None

        spot = (hist.get("spot") or {}).get(hid) or {}
        cutoff = (today - dt.timedelta(days=SPOT_DAYS)).isoformat()
        tot = [v for d, v in spot.items() if d >= cutoff]
        n = sum(v[1] for v in tot)
        if n:
            r["spot_w"], r["spot_n"] = round(sum(v[0] for v in tot) / n, 2), n
        mine = host_kwh.get(hid) or {}
        for days in (7, 30):
            since = (today - dt.timedelta(days=days - 1)).isoformat()
            got = [v for d, v in mine.items() if d >= since]
            r[f"kwh{days}"] = round(sum(v[0] for v in got), 4) if got else None
            r[f"hours{days}"] = round(sum(v[1] for v in got), 2) if got else None
        rows.append(r)
        count_into(day, fleet_name, plat, computers=1, sleep_off=r["sleep_off"] or 0,
                   never_slept=r["never_slept"] or 0, measured=int(r["measured"]))

    keep = set(ids)
    for name in ("energy", "host_kwh", "spot", "spot_seen"):
        store = hist.get(name) or {}
        for hid in list(store):
            if hid not in keep:
                del store[hid]
    cutoff = (today - dt.timedelta(days=HOST_KWH_DAYS)).isoformat()
    for hid, days in host_kwh.items():
        host_kwh[hid] = {d: v for d, v in days.items() if d >= cutoff}
    spot_cut = (today - dt.timedelta(days=SPOT_DAYS)).isoformat()
    for hid, days in (hist.get("spot") or {}).items():
        hist["spot"][hid] = {d: v for d, v in days.items() if d >= spot_cut}
    hist["kwh_day"] = trim_daily(kwh_day, TREND_DAYS, today)

    # kWh lives in kwh_day, so merge it into copies and keep the saved trend lean.
    trend = {d: {k: dict(v) for k, v in counts.items()} for d, counts in save_trend(hist, today, day)}
    for d, by_key in hist["kwh_day"].items():
        merged = trend.setdefault(d, {})
        for k, (kwh, co2) in by_key.items():
            merged.setdefault(k, {}).update(kwh=round(kwh, 4), co2=round(co2, 1))
    return {
        "generated_at": snap["generated_at"], "fleet_url": snap["fleet_url"], "history_since": hist["since"],
        "rows": rows, "trend": [[d, trend[d]] for d in sorted(trend)],
        "grid": {"fallback": fallback, "fallback_from": fallback_from, "source": GRID_SOURCE},
        "never_slept_days": NEVER_SLEPT_DAYS, "long_display_min": LONG_DISPLAY_MIN, "spot_days": SPOT_DAYS,
        "virtual": sum(1 for hid, h in hosts.items() if platform_of(h) and is_virtual(h)),
        "reports": {k: bool((info.get(k) or {}).get("found")) for k in ("mac_energy", "mac_sleep", "win_power", "lin_power")},
    }


# ---------------------------------------------------------------- render

# ---------------------------------------------------------------- policies

def build_policies(snap, hist):
    """Each policy's pass, fail, and no-result counts per fleet and platform, kept per
    day for a year, so the page can show any day since the history began. Daily totals
    are kept for all policies, patch policies (p_), and the rest (o_), and again for
    critical policies alone (c_, cp_, co_)."""
    now = parse_ts(snap["generated_at"])
    today = now.date()
    D = today.isoformat()
    hist.setdefault("schema", 1)
    hist.setdefault("since", D)
    # "fleet|platform" keys, referenced by index from each day's rows.
    keys = hist.setdefault("keys", [])
    index = {k: i for i, k in enumerate(keys)}
    hosts = {str(h["id"]): h for h in snap["hosts"]}
    fleet_names = {f["id"]: f["name"] for f in snap.get("fleets") or []}
    info = snap.get("policies") or {}

    counts, failing, active, day = {}, {}, [], {}
    for hid, det in (snap.get("host_details") or {}).items():
        h = hosts.get(hid)
        plat = platform_of(h) if h else None
        results = det.get("policies") or []
        if not plat or not results or not is_active(h, now):
            continue
        active.append(hid)
        fleet = h.get("team_name") or "Unassigned"
        fp = f"{fleet}|{plat}"
        if fp not in index:
            index[fp] = len(keys)
            keys.append(fp)
        tally = {k: [0, 0] for k in ("", "p_", "o_", "c_", "cp_", "co_")}
        for pid, r in results:
            c = counts.setdefault(str(pid), {}).setdefault(index[fp], [0, 0, 0])
            c[0 if r == 1 else 1 if r == 0 else 2] += 1
            if r == 0:
                failing.setdefault(str(pid), []).append(int(hid))
            if r is not None:
                p = info.get(str(pid)) or {}
                t = "p_" if p.get("patch") else "o_"
                for kind in ("", t, "c_", "c" + t) if p.get("critical") else ("", t):
                    tally[kind][0 if r == 1 else 1] += 1
        for kind, (passed, failed) in tally.items():
            count_into(day, fleet, plat, **{kind + "computers": int(bool(passed or failed)), kind + "all_pass": int(passed > 0 and not failed),
                                            kind + "any_fail": int(failed > 0), kind + "passed": passed, kind + "failed": failed})

    days = hist.setdefault("days", {})
    days[D] = {pid: [[ki, *c] for ki, c in sorted(by_key.items())] for pid, by_key in sorted(counts.items())}
    hist["days"] = days = trim_daily(days, TREND_DAYS, today)
    # Name, critical, platform, and fleet for every policy in the kept days, current ones updated.
    names = hist.setdefault("policies", {})
    for pid, p in info.items():
        names[pid] = [p["name"], int(p["critical"]), p["platform"], fleet_names.get(p["fleet_id"], "") if p["fleet_id"] else "",
                      int(bool(p.get("patch")))]
    seen = {pid for rows in days.values() for pid in rows}
    for pid in [p for p in names if p not in seen]:
        del names[pid]

    return {
        "generated_at": snap["generated_at"], "fleet_url": snap["fleet_url"], "history_since": hist["since"],
        "keys": keys, "policies": names, "days": [[d, days[d]] for d in sorted(days)],
        "current": {pid: {"d": p["description"], "r": p["resolution"]} for pid, p in info.items() if pid in counts},
        "failing": failing, "hosts": host_map(hosts, active),
        "trend": save_trend(hist, today, day),
    }


# ---------------------------------------------------------------- experience

# The experience score rolls the other dashboards up into one score per computer.
# The history keeps each computer's signals, not its score, one character per
# signal per day: "0" to "9" and "a" to "z" for 0 to 35, "." when it didn't
# report. The page scores them with the current settings, so a settings change
# applies to every day it shows. A number signal stores min(cap, value // step);
# a levels signal stores its level's index, worst first. Signals are matched by
# ID across runs, so add new ones anywhere, and never reuse a retired ID.
EXP_CODES = "0123456789abcdefghijklmnopqrstuvwxyz"
EXP_CATEGORIES = [
    ("performance", "Performance", "Whether the computer keeps up: memory pressure, restarts, and room on disk."),
    ("device", "Device health", "Whether the hardware is up to the job: CPU age, memory, and battery."),
    ("security", "Security", "Whether the computer is protected: encryption, OS updates, built-in protections, policies, and vulnerabilities."),
    ("software", "Software", "Whether apps are current and stable."),
    ("connectivity", "Connectivity", "The network under the computer."),
]
OFF_ON = [["off", "Off"], ["on", "On"]]
EXP_SIGNALS = [
    {"id": "strain", "cat": "performance", "label": "Memory pressure", "plats": ["macos"], "kind": "number",
     "unit": "days", "step": 1, "cap": 7, "better": "lower",
     "about": "Days in the last 7 with heavy swapping, from the Device health report, weighed by uptime as on Hardware lifecycle."},
    {"id": "uptime", "cat": "performance", "label": "Days since restart", "plats": None, "kind": "number",
     "unit": "days", "step": 1, "cap": 35, "better": "lower", "about": "Days since the computer last restarted, from Fleet."},
    {"id": "disk_free", "cat": "performance", "label": "Free disk space", "plats": None, "kind": "number",
     "unit": "%", "step": 2, "cap": 35, "better": "higher", "about": "Share of the disk that's free, from Fleet."},
    {"id": "cpu_age", "cat": "device", "label": "CPU age", "plats": None, "kind": "number",
     "unit": "years", "step": 1, "cap": 15, "better": "lower", "about": "Years since the CPU came out, as on Hardware lifecycle."},
    {"id": "ram", "cat": "device", "label": "Memory (RAM)", "plats": None, "kind": "levels",
     "levels": [["lt8", "Under 8 GB"], ["8", "8 to 15 GB"], ["16", "16 to 23 GB"], ["24", "24 to 31 GB"],
                ["32", "32 to 63 GB"], ["64", "64 GB or more"]], "about": "Installed memory, from Fleet."},
    {"id": "battery", "cat": "device", "label": "Battery health", "plats": None, "kind": "levels",
     "levels": [["service", "Needs service"], ["worn", "Worn"], ["good", "Good"]],
     "about": "Good is 80% or more of the battery's design capacity, worn is 60 to 79%, and needs service is less, or when the OS recommends service. Computers without a battery don't count."},
    {"id": "disk_encryption", "cat": "security", "label": "Disk encryption", "plats": None, "kind": "levels",
     "levels": OFF_ON, "about": "FileVault, BitLocker, or LUKS, from Fleet."},
    {"id": "os_current", "cat": "security", "label": "OS up to date", "plats": None, "kind": "levels",
     "levels": [["unsupported", "Release no longer updated"], ["behind", "Missing updates"],
                ["older", "Patched, older release"], ["newest", "Newest"]],
     "about": "Measured as on Patch velocity: against Apple's newest macOS, the latest update for each Windows release, and the newest point release of each Linux release in the fleet."},
    {"id": "firewall", "cat": "security", "label": "Firewall", "plats": ["macos", "windows"], "kind": "levels",
     "levels": OFF_ON, "about": "From the macOS Security posture and Windows firewall status reports."},
    {"id": "gatekeeper", "cat": "security", "label": "Gatekeeper", "plats": ["macos"], "kind": "levels",
     "levels": OFF_ON, "about": "From the macOS Security posture report."},
    {"id": "sip", "cat": "security", "label": "System Integrity Protection", "plats": ["macos"], "kind": "levels",
     "levels": OFF_ON, "about": "From the macOS Security posture report."},
    {"id": "secure_boot", "cat": "security", "label": "Secure Boot", "plats": ["windows"], "kind": "levels",
     "levels": OFF_ON, "about": "From the Secure Boot status report."},
    {"id": "tpm", "cat": "security", "label": "TPM", "plats": ["windows"], "kind": "levels",
     "levels": OFF_ON, "about": "Active TPM, from the TPM status report."},
    {"id": "antivirus", "cat": "security", "label": "Antivirus", "plats": ["windows"], "kind": "levels",
     "levels": OFF_ON, "about": "From Windows Security Center, in the firewall status report."},
    {"id": "critical_policies", "cat": "security", "label": "Failing critical policies", "plats": None, "kind": "number",
     "unit": "", "step": 1, "cap": 35, "better": "lower", "about": "Fleet policies marked critical that the computer fails."},
    {"id": "policies", "cat": "security", "label": "Failing policies", "plats": None, "kind": "number",
     "unit": "", "step": 1, "cap": 35, "better": "lower", "about": "Fleet policies the computer fails, critical or not."},
    {"id": "vulns", "cat": "security", "label": "Critical vulnerabilities", "plats": None, "kind": "number",
     "unit": "", "step": 1, "cap": 35, "better": "lower",
     "about": "Software vulnerabilities on the computer rated critical (CVSS 9 or higher), from Fleet Premium."},
    {"id": "ai_risk", "cat": "security", "label": "High-risk AI findings", "plats": None, "kind": "number",
     "unit": "", "step": 1, "cap": 35, "better": "lower", "about": "High-risk findings on AI governance."},
    {"id": "apps_behind", "cat": "software", "label": "Apps behind on updates", "plats": None, "kind": "number",
     "unit": "", "step": 1, "cap": 35, "better": "lower",
     "about": "Apps on Patch velocity, installed on 3 or more computers, that aren't on their newest version."},
    {"id": "crashes", "cat": "software", "label": "Crash reports, last 30 days", "plats": ["macos"], "kind": "number",
     "unit": "", "step": 1, "cap": 35, "better": "lower", "about": "Kernel panics and app crash reports, from the OS health report."},
    {"id": "wifi", "cat": "connectivity", "label": "Wi-Fi signal", "plats": ["macos"], "kind": "levels",
     "levels": [["unusable", "Unusable"], ["poor", "Poor"], ["fair", "Fair"], ["good", "Good"], ["excellent", "Excellent"]],
     "about": "Signal strength, as on Connectivity. Macs on Ethernet don't count."},
    {"id": "checkin", "cat": "connectivity", "label": "Last check-in", "plats": None, "kind": "number",
     "unit": "days", "step": 1, "cap": 35, "better": "lower", "about": "Days since the computer last checked in with Fleet."},
]
EXP_BY_ID = {s["id"]: s for s in EXP_SIGNALS}

# Fleet's starting point. Admins change it on the page, or with a JSON file in the
# same shape (DEX_SCORING_FILE or run.py --scoring). Weights are relative within
# their group. bands: [threshold, points] in order, the last threshold null for
# everything else; "at most" for a lower-is-better signal, "at least" otherwise.
# missing: "skip" leaves the signal out, "neutral" gives it the neutral points,
# "worst" its lowest points. grades: [letter, lowest score], anything lower is F.
DEFAULT_SCORING = {
    "version": 1,
    # US letter grades. Points are set so a computer that's fine but not ideal (16 GB,
    # a restart in the last two weeks, a CPU up to 4 years old) still earns an A.
    "grades": [["A", 90], ["B", 80], ["C", 70], ["D", 60]],
    "target": 80,
    "stale_days": 7,
    "min_cohort": 3,
    "host_views": True,
    "categories": {
        "performance": {"weight": 30, "signals": {
            "strain": {"weight": 40, "bands": [[0, 100], [1, 90], [3, 65], [None, 35]]},
            "uptime": {"weight": 35, "bands": [[7, 100], [14, 85], [30, 55], [None, 30]]},
            "disk_free": {"weight": 25, "bands": [[20, 100], [10, 80], [6, 45], [None, 20]]}}},
        "device": {"weight": 20, "signals": {
            "cpu_age": {"weight": 40, "bands": [[2, 100], [4, 90], [6, 65], [None, 35]]},
            "ram": {"weight": 35, "points": {"lt8": 30, "8": 60, "16": 90, "24": 95, "32": 100, "64": 100}},
            "battery": {"weight": 25, "points": {"service": 30, "worn": 70, "good": 100}}}},
        "security": {"weight": 30, "signals": {
            "disk_encryption": {"weight": 25, "points": {"off": 0, "on": 100}},
            # Missing an update is often a rollout in progress, not neglect.
            "os_current": {"weight": 20, "points": {"unsupported": 10, "behind": 70, "older": 85, "newest": 100}},
            "firewall": {"weight": 10, "points": {"off": 0, "on": 100}},
            "gatekeeper": {"weight": 5, "points": {"off": 0, "on": 100}},
            "sip": {"weight": 5, "points": {"off": 0, "on": 100}},
            "secure_boot": {"weight": 5, "points": {"off": 0, "on": 100}},
            "tpm": {"weight": 5, "points": {"off": 0, "on": 100}},
            "antivirus": {"weight": 5, "points": {"off": 0, "on": 100}},
            "critical_policies": {"weight": 10, "bands": [[0, 100], [None, 0]]},
            "policies": {"weight": 5, "bands": [[0, 100], [1, 80], [3, 60], [6, 40], [None, 25]]},
            # Most developer computers carry a few; the count still separates the worst.
            "vulns": {"weight": 5, "bands": [[0, 100], [5, 85], [15, 70], [34, 55], [None, 40]]},
            "ai_risk": {"weight": 0, "bands": [[0, 100], [1, 60], [None, 20]]}}},
        "software": {"weight": 20, "signals": {
            # Apps that update on their own often wait for a relaunch, so a few behind is normal.
            "apps_behind": {"weight": 60, "bands": [[0, 100], [2, 90], [4, 80], [7, 65], [11, 50], [None, 35]]},
            "crashes": {"weight": 40, "bands": [[0, 100], [1, 90], [4, 70], [9, 50], [None, 30]]}}},
        "connectivity": {"weight": 0, "signals": {
            "wifi": {"weight": 100, "points": {"unusable": 20, "poor": 50, "fair": 75, "good": 95, "excellent": 100}},
            "checkin": {"weight": 0, "bands": [[1, 100], [7, 60], [None, 0]]}}},
    },
}
# The signal history keeps a year of days when it fits, and never less than
# EXP_MIN_DAYS. It's capped at about EXP_MAX_BYTES once compressed, and at
# EXP_HOST_DAYS computer-days, which bounds the time spent rescoring it each run:
# a year up to about 13,000 computers, 50 days at 100,000.
EXP_MAX_BYTES = int(os.environ.get("DEX_EXP_BYTES") or 30_000_000)
EXP_HOST_DAYS = int(os.environ.get("DEX_EXP_HOST_DAYS") or 5_000_000)
EXP_MIN_DAYS, EXP_MAX_DAYS = 35, 366
SCORING_FILE = os.environ.get("DEX_SCORING_FILE") or ""
# The artifact's name, shown as the overview's title and in the browser tab.
TITLE = os.environ.get("DEX_TITLE") or "DEX dashboards"
EXP_FACT_APPS = 12


def _is_num(v):
    return isinstance(v, (int, float)) and not isinstance(v, bool) and v == v


def scoring_config(user):
    """The default settings with a saved or file copy's valid values on top. The page's
    mergeScoring() does the same, so both score alike."""
    cfg = copy.deepcopy(DEFAULT_SCORING)
    if not isinstance(user, dict):
        return cfg
    for k, lo, hi in (("target", 0, 100), ("stale_days", 1, 35), ("min_cohort", 1, 100)):
        if _is_num(user.get(k)):
            cfg[k] = min(hi, max(lo, user[k]))
    if isinstance(user.get("host_views"), bool):
        cfg["host_views"] = user["host_views"]
    grades = user.get("grades")
    if (isinstance(grades, list) and grades and all(isinstance(g, list) and len(g) == 2 and isinstance(g[0], str)
                                                    and g[0].strip() and _is_num(g[1]) for g in grades)):
        cfg["grades"] = sorted(([g[0].strip()[:3], min(100, max(0, g[1]))] for g in grades), key=lambda g: -g[1])
    ucats = user.get("categories") if isinstance(user.get("categories"), dict) else {}
    for cid, cat in cfg["categories"].items():
        uc = ucats.get(cid)
        if not isinstance(uc, dict):
            continue
        if _is_num(uc.get("weight")):
            cat["weight"] = max(0, uc["weight"])
        usigs = uc.get("signals") if isinstance(uc.get("signals"), dict) else {}
        for sid, sc in cat["signals"].items():
            us = usigs.get(sid)
            if not isinstance(us, dict):
                continue
            if _is_num(us.get("weight")):
                sc["weight"] = max(0, us["weight"])
            if us.get("missing") in ("skip", "neutral", "worst"):
                sc["missing"] = us["missing"]
            if _is_num(us.get("neutral")):
                sc["neutral"] = min(100, max(0, us["neutral"]))
            if "points" in sc and isinstance(us.get("points"), dict):
                for k in sc["points"]:
                    if _is_num(us["points"].get(k)):
                        sc["points"][k] = min(100, max(0, us["points"][k]))
            bands = us.get("bands")
            if "bands" in sc and isinstance(bands, list) and bands and all(
                    isinstance(b, list) and len(b) == 2 and (b[0] is None or _is_num(b[0])) and _is_num(b[1]) for b in bands):
                lower = EXP_BY_ID[sid]["better"] == "lower"
                ts = sorted((b for b in bands if b[0] is not None), key=lambda b: b[0] if lower else -b[0])
                rest = next((b[1] for b in bands if b[0] is None), ts[-1][1] if ts else 0)
                sc["bands"] = [[b[0], min(100, max(0, b[1]))] for b in ts] + [[None, min(100, max(0, rest))]]
    return cfg


def exp_code(sig, value):
    if value is None:
        return "."
    if sig["kind"] == "levels":
        keys = [k for k, _ in sig["levels"]]
        return EXP_CODES[keys.index(value)] if value in keys else "."
    return EXP_CODES[max(0, min(sig["cap"], int(value // sig["step"])))]


def meets(score, cutoff):
    """Whether a score reaches a cutoff, by the whole number the pages show. Same as base.js's
    meets(): halves round up, where Python's round() would take 80.5 to 80."""
    return int(score + 0.5) >= cutoff


def exp_scorer(cfg):
    """score(block, platform) -> (composite or None, {category: score}) for one
    computer-day. Same arithmetic, in the same order, as the page's scorer."""
    plan = []
    for cid, cat in cfg["categories"].items():
        sigs = []
        for sid, sc in cat["signals"].items():
            sig = EXP_BY_ID.get(sid)
            if not sig or sc["weight"] <= 0:
                continue
            if sig["kind"] == "levels":
                pts = [float(sc["points"].get(k, 0)) for k, _ in sig["levels"]]
            else:
                pts = []
                for code in range(sig["cap"] + 1):
                    v = code * sig["step"]
                    pts.append(float(next((p for t, p in sc["bands"]
                                           if t is None or (v <= t if sig["better"] == "lower" else v >= t)), 0)))
            vals = list(sc["points"].values()) if sig["kind"] == "levels" else [p for _, p in sc["bands"]]
            missing = sc.get("missing", "skip")
            miss = None if missing == "skip" else float(sc.get("neutral", 75)) if missing == "neutral" else float(min(vals))
            sigs.append((EXP_INDEX[sid], sig["plats"], float(sc["weight"]), pts, miss))
        plan.append((cid, float(cat["weight"]), sigs))
    cache = {}

    def score(block, plat):
        key = (block, plat)
        if key in cache:
            return cache[key]
        total = total_w = 0.0
        cats = {}
        for cid, cw, sigs in plan:
            sw = sp = 0.0
            for i, plats, w, pts, miss in sigs:
                if plats and plat not in plats:
                    continue
                c = block[i]
                if c == ".":
                    if miss is None:
                        continue
                    p = miss
                else:
                    p = pts[min(len(pts) - 1, EXP_CODES.index(c))]
                sw += w
                sp += w * p
            if sw > 0:
                cats[cid] = sp / sw
                if cw > 0:
                    total += cw * cats[cid]
                    total_w += cw
        cache[key] = (total / total_w if total_w > 0 else None, cats)
        return cache[key]
    return score


EXP_INDEX = {s["id"]: i for i, s in enumerate(EXP_SIGNALS)}


def exp_os_state(t, v):
    """(level, the version that counts as current for it) for one computer's OS, as on Patch velocity."""
    if on_hotpatch(t, v):
        return "newest", v
    lines = t.get("lines")
    if not lines:
        return ("newest" if vcmp(v, t["newest"]) >= 0 else "behind"), t["newest"]
    latest = lines.get(os_line(t["key"], v))
    if not latest:
        return "unsupported", None
    if vcmp(v, latest) < 0:
        return "behind", latest
    if t.get("per_release") or vcmp(v, t["newest"]) >= 0:
        return "newest", latest
    return "older", latest


def exp_ram(gb):
    if not gb:
        return None
    return "lt8" if gb < 7.5 else "8" if gb < 15.5 else "16" if gb < 23.5 else "24" if gb < 31.5 else "32" if gb < 63.5 else "64"


def exp_battery(m):
    pct, score, fleet = m.get("battery_pct"), m.get("battery_score"), (m.get("battery_fleet") or "").lower()
    if m.get("battery_service") or score == "replace":
        return "service"
    if pct is not None:
        return "good" if pct >= 80 else "worn" if pct >= 60 else "service"
    if score in ("good", "degraded"):
        return "good" if score == "good" else "worn"
    return "good" if fleet in ("normal", "good") else None


def exp_os_cohort(plat, os_version):
    if plat == "macos":
        m = re.search(r"(\d+)", os_version or "")
        return f"macOS {m.group(1)}" if m else "macOS"
    if plat == "windows":
        w = windows_os(os_version or "")
        return w[0] if w else (os_version or "Windows")
    lin = linux_os(os_version or "")
    return lin[0] if lin else (os_version or "Linux")


def build_experience(snap, hist, pages, page_hists, scoring=None, scoring_source="built-in"):
    """One score per computer from the other dashboards' data, so build it after them.
    pages: their page data from this run. page_hists: their histories, already updated."""
    now = parse_ts(snap["generated_at"])
    today = now.date()
    D = today.isoformat()
    hist.setdefault("schema", 1)
    hist.setdefault("since", D)
    cfg = scoring_config(scoring)
    hosts = {str(h["id"]): h for h in snap["hosts"]}
    details = snap.get("host_details") or {}
    pinfo = snap.get("policies") or {}
    os_health = snap.get("os_health") or {}
    life = {str(m["id"]): m for m in pages["lifecycle"]["devices"]}
    controls = {hid: r.get("c") or {} for hid, r in pages["analytics"]["hosts"].items()}
    conn = {str(r["id"]): r for r in pages["connectivity"]["rows"]}
    strain_hist = (page_hists.get("lifecycle") or {}).get("strain") or {}
    week_ago = (today - dt.timedelta(days=7)).isoformat()

    ai = pages["ai"]
    sev = {f: r["sev"] for f, r in ai["risks"].items()}
    ai_high, ai_labels = {}, {}
    for hid, flag, *_ in ai["findings"]:
        if sev.get(flag) == "high":
            ai_high[str(hid)] = ai_high.get(str(hid), 0) + 1
            ai_labels.setdefault(str(hid), set()).add(ai["risks"][flag]["label"])
    ai_reported = {hid for hid, r in ai["hosts"].items() if r.get("r")}

    os_state, behind, app_plats = {}, {}, set()
    for t in pages["patch"]["titles"]:
        if t["type"] == "os":
            for hid, v, *_ in t["i"]:
                level, target = exp_os_state(t, v)
                os_state[str(hid)] = (level, v, target)
        elif len(t["i"]) >= MIN_INSTALLS and t.get("newest"):
            app_plats.add(t["p"])
            for hid, v, *_ in t["i"]:
                if vcmp(v, t["newest"]) < 0:
                    behind.setdefault(str(hid), []).append([t["name"], v, t["newest"]])

    def onoff(v):
        return None if v is None else ("on" if v else "off")

    blocks, facts = {}, {}
    for hid, h in hosts.items():
        plat = platform_of(h)
        if not plat or is_virtual(h) or not is_active(h, now):
            continue
        m = life.get(hid) or {}
        c = controls.get(hid) or {}
        det = details.get(hid) or {}
        seen = parse_ts(h.get("seen_time"))
        up = (h["uptime"] / 1e9 / 86400) if h.get("uptime") else None
        disk = h.get("percent_disk_space_available")
        if not disk and not h.get("gigs_disk_space_available"):
            disk = None
        week = [v for d, v in (strain_hist.get(hid) or {}).items() if d > week_ago]
        results = det.get("policies") or []
        failing = [pid for pid, r in results if r == 0]
        crash = os_health.get(hid) if plat == "macos" else None
        crashes = num(crash.get("crashes_30d")) if crash and fresh_row(crash, now, 7) else None
        os_level = os_state.get(hid)
        values = {
            "strain": sum(v[0] for v in week) if plat == "macos" and week else None,
            "uptime": up,
            "disk_free": disk,
            "cpu_age": max(0, today.year - m["cpu_year"]) if m.get("cpu_year") else None,
            "ram": exp_ram(m.get("ram")),
            "battery": exp_battery(m),
            "disk_encryption": onoff(h.get("disk_encryption_enabled")),
            "os_current": os_level[0] if os_level else None,
            "firewall": onoff(c.get("firewall")), "gatekeeper": onoff(c.get("gatekeeper")), "sip": onoff(c.get("sip")),
            "secure_boot": onoff(c.get("secure_boot")), "tpm": onoff(c.get("tpm")), "antivirus": onoff(c.get("antivirus")),
            "critical_policies": sum(1 for pid in failing if (pinfo.get(str(pid)) or {}).get("critical")) if results else None,
            "policies": len(failing) if results else None,
            "vulns": h.get("critical_vulns"),
            "ai_risk": ai_high.get(hid, 0) if hid in ai_reported else None,
            "apps_behind": len(behind.get(hid, [])) if plat in app_plats else None,
            "crashes": crashes,
            "wifi": (conn.get(hid) or {}).get("quality"),
            "checkin": days_between(seen, now) if seen else None,
        }
        blocks[hid] = "".join(exp_code(s, values[s["id"]]) for s in EXP_SIGNALS)
        w = conn.get(hid) or {}
        f = {
            "model": m.get("model"), "chip": m.get("chip"), "ram": m.get("ram"),
            "os": [h.get("os_version") or "", os_level[2] if os_level else None],
            "up": round(up, 1) if up is not None else None,
            "disk": round(disk, 1) if _is_num(disk) else None, "gb": h.get("gigs_disk_space_available"),
            "verdict": m.get("verdict"), "battery": m.get("battery_pct"), "cycles": m.get("battery_cycles"),
            "warranty": m.get("warranty"), "seen": h.get("seen_time"),
            "wifi": [w["rssi"], w["quality"]] if w.get("rssi") is not None else None,
            "apps": sorted(behind.get(hid, []), key=lambda a: a[0].lower())[:EXP_FACT_APPS],
            "apps_more": max(0, len(behind.get(hid, [])) - EXP_FACT_APPS),
            "pol": failing, "ai": sorted(ai_labels.get(hid, [])), "crashes": crashes,
        }
        facts[hid] = {k: v for k, v in f.items() if v not in (None, [], "", 0)}

    # Keep each computer's days aligned from one start date, matching stored signals by ID.
    ids = [s["id"] for s in EXP_SIGNALS]
    S = len(ids)
    old_ids = hist.get("signals") or ids
    codes = hist.get("codes") or {}
    start = dt.date.fromisoformat(hist.get("start") or D)
    if start > today:
        start, codes = today, {}
    if old_ids != ids:
        pos = [old_ids.index(i) if i in old_ids else None for i in ids]
        n_old = len(old_ids)
        codes = {hid: "".join("".join(s[d * n_old + p] if p is not None else "." for p in pos)
                              for d in range(len(s) // n_old)) for hid, s in codes.items()}
    n_days = (today - start).days + 1
    blank = "." * S
    for hid in list(codes):
        if hid not in hosts:
            del codes[hid]
    for hid in set(codes) | set(blocks):
        s = codes.get(hid, "")[:(n_days - 1) * S]
        s += blank * (n_days - 1 - len(s) // S)
        codes[hid] = s + blocks.get(hid, blank)
    # Every kept history counts, not only today's active computers: an enrolled computer
    # that stopped checking in still keeps its days, and each run rescores them.
    kept_hosts = max(1, len(codes))
    per_day = kept_hosts * S
    chars = sum(len(c) for c in codes.values())
    ratio = chars / max(1, len(encode(codes))) if chars else 1
    window = min(EXP_MAX_DAYS, max(EXP_MIN_DAYS, min(int(EXP_MAX_BYTES * ratio) // per_day,
                                                     EXP_HOST_DAYS // kept_hosts)))
    if n_days > window:
        drop = n_days - window
        codes = {hid: s[drop * S:] for hid, s in codes.items()}
        start += dt.timedelta(days=drop)
        n_days = window
    codes = {hid: s for hid, s in codes.items() if s.strip(".")}
    hist.update(signals=ids, start=start.isoformat(), codes=codes)

    # The overview's card reads the daily trend, scored with the build's settings. The
    # days the signal history still holds are rescored each run, so they follow changes.
    score = exp_scorer(cfg)
    chk = EXP_INDEX["checkin"]
    day_rows = {}
    for hid, s in codes.items():
        h = hosts[hid]
        plat, fleet = platform_of(h), h.get("team_name") or "Unassigned"
        for di in range(n_days):
            block = s[di * S:(di + 1) * S]
            if block == blank or (block[chk] != "." and EXP_CODES.index(block[chk]) > cfg["stale_days"]):
                continue
            comp, cats = score(block, plat)
            if comp is None:
                continue
            d = (start + dt.timedelta(days=di)).isoformat()
            count_into(day_rows.setdefault(d, {}), fleet, plat, scored=1, score10=round(comp * 10),
                       good=int(meets(comp, cfg["target"])),
                       **{f"c_{c}": round(v * 10) for c, v in cats.items()}, **{f"n_{c}": 1 for c in cats})
    kept = {d: v for d, v in (hist.get("trend") or {}).items() if d < start.isoformat()}
    hist["trend"] = trim_daily({**kept, **day_rows}, TREND_DAYS, today)
    hist["grades"], hist["target"] = cfg["grades"], cfg["target"]
    hist["weights"] = {c: cat["weight"] for c, cat in cfg["categories"].items()}

    names = {"fleets": [], "models": [], "chips": [], "oses": [], "depts": []}
    lookup = {k: {} for k in names}

    def ix(kind, value):
        value = value or ""
        if value not in lookup[kind]:
            lookup[kind][value] = len(names[kind])
            names[kind].append(value)
        return lookup[kind][value]

    out_hosts = []
    for hid in sorted(codes, key=int):
        h, m = hosts[hid], life.get(hid) or {}
        plat = platform_of(h)
        out_hosts.append([int(hid), host_name(h), ix("fleets", h.get("team_name") or "Unassigned"), plat,
                          ix("models", m.get("model") or h.get("hardware_model")), ix("chips", m.get("chip_family")),
                          ix("oses", exp_os_cohort(plat, h.get("os_version"))),
                          ix("depts", (details.get(hid) or {}).get("department")), codes[hid]])
    used = {str(pid) for f in facts.values() for pid in f.get("pol", [])}
    return {
        "generated_at": snap["generated_at"], "fleet_url": snap["fleet_url"], "history_since": hist["since"],
        "categories": [{"id": c, "label": label, "about": about} for c, label, about in EXP_CATEGORIES],
        "signals": [{k: v for k, v in s.items() if v is not None} for s in EXP_SIGNALS],
        "codes": EXP_CODES, "scoring": cfg, "scoring_source": scoring_source, "builtin": DEFAULT_SCORING,
        "start": start.isoformat(), "days": n_days, "names": names, "hosts": out_hosts, "facts": facts,
        "policy_names": {pid: [pinfo[pid]["name"], int(bool(pinfo[pid].get("critical")))] for pid in sorted(used) if pid in pinfo},
        "reports": {"vulns": any(h.get("critical_vulns") is not None for h in snap["hosts"])},
    }


def load_scoring(path):
    """Settings from a JSON file, or None when there's no file. A file that isn't valid
    JSON stops the run, so a typo doesn't quietly reset everyone's scores."""
    if not path or not os.path.exists(path) or os.path.getsize(path) == 0:
        return None
    try:
        with open(path) as f:
            return json.load(f)
    except ValueError as e:
        sys.exit(f"FATAL: {path} isn't valid JSON: {e}")


BUILDERS = {"lifecycle": build_lifecycle, "software": build_software, "patch": build_patch, "ai": build_ai,
            "connectivity": build_connectivity, "analytics": build_analytics,
            "sustainability": build_sustainability, "policies": build_policies}


# ---------------------------------------------------------------- overview

OVERVIEW_DAYS = 30
# The trend fields each overview card reads, from that page's history.
OVERVIEW_FIELDS = {
    "lifecycle": ("refresh", "battery", "investigate", "old", "scored"),
    "software": ("seats", "idle"),
    "patch": ("app_installs", "app_current", "os_installs", "os_patched", "updates"),
    "ai": ("reported", "ai", "act", "high", "med", "u_s"),
    "connectivity": ("computers", "fresh24", "stale7", "weak", "persistent"),
    "analytics": ("computers", "all_fresh", "disk_known", "disk_on", "agent_current", "failing"),
    "sustainability": ("kwh", "co2", "sleep_off", "never_slept"),
    "policies": ("computers", "all_pass", "any_fail", "passed", "failed", "o_passed", "o_failed"),
    "experience": ("scored", "score10", "good", *(f"{p}_{c}" for c, _, _ in EXP_CATEGORIES for p in ("c", "n"))),
}


# Order of the nav bar on every page: the overview, the experience score, the overview's
# other cards, then Policies and Analytics.
NAV_PAGES = ("overview", "experience", "ai", "connectivity", "lifecycle", "patch", "software", "sustainability",
             "policies", "analytics")


def nav_links(here):
    """Each page's link from page `here`. All pages live in one artifact (or one site):
    the overview at the root, each dashboard in its own folder. Links name index.html,
    because some web hosts don't serve a folder's index.html for "page/"."""
    up = "" if here == "overview" else "../"
    return {p: f"{up}index.html" if p == "overview" else f"{up}{p}/index.html" for p in NAV_PAGES}


# A dashboard in its own folder is a second HTML page in the artifact. Claude adds the
# document head only to the artifact's main page, so the others need their own.
DOC_HEAD = '<!doctype html>\n<meta charset="utf-8">\n<meta name="viewport" content="width=device-width,initial-scale=1">\n'


def build_overview(snap, page_hists):
    """Reads the daily counts each page just saved, so every number matches that page's trend."""
    today = parse_ts(snap["generated_at"]).date()
    cutoff = (today - dt.timedelta(days=OVERVIEW_DAYS)).isoformat()
    pages = {}
    for page, fields in OVERVIEW_FIELDS.items():
        hist = page_hists.get(page) or {}
        trend = {d: {k: dict(v) for k, v in by_key.items()} for d, by_key in (hist.get("trend") or {}).items()}
        # Sustainability keeps kWh and CO2 apart from its trend.
        for d, by_key in (hist.get("kwh_day") or {}).items():
            for k, (kwh, co2) in by_key.items():
                trend.setdefault(d, {}).setdefault(k, {}).update(kwh=round(kwh, 4), co2=round(co2, 1))
        # AI governance keeps agent usage apart from its trend too. Days before
        # the trend began would draw as zeros on the card's sparkline.
        for d, by_key in (hist.get("usage") or {}).items():
            if d < (hist.get("since") or d):
                continue
            for k, v in by_key.items():
                trend.setdefault(d, {}).setdefault(k, {}).update({f: v[f] for f in fields if f in v})
        rows = []
        for d in sorted(trend):
            if d <= cutoff:
                continue
            keep = {k: {f: v[f] for f in fields if v.get(f)} for k, v in trend[d].items()}
            rows.append([d, {k: v for k, v in keep.items() if v}])
        pages[page] = {"since": hist.get("since"), "fields": list(fields), "trend": rows,
                       **({"usage_since": hist["usage_since"]} if hist.get("usage_since") else {})}
        if page == "experience":
            cfg = scoring_config({"grades": hist.get("grades"), "target": hist.get("target")})
            weights = hist.get("weights") or {c: cat["weight"] for c, cat in cfg["categories"].items()}
            pages[page].update(grades=cfg["grades"], target=cfg["target"],
                               categories=[[c, label, weights.get(c, 0)] for c, label, _ in EXP_CATEGORIES])
    hosts = {}
    for h in snap["hosts"]:
        plat = platform_of(h)
        if plat:
            key = f"{h.get('team_name') or 'Unassigned'}|{plat}"
            hosts[key] = hosts.get(key, 0) + 1
    return {"generated_at": snap["generated_at"], "fleet_url": snap["fleet_url"], "hosts": hosts, "pages": pages}


# The overview's data stays in its page; the dashboards fetch theirs.
INLINE_PAGES = {"overview"}
# Past this, the overview's data goes in its page compressed: each card's daily trend
# repeats every fleet's name, which adds up with hundreds of fleets.
INLINE_RAW_LIMIT = 4_000_000


def page_files(data):
    """{published name: encoded text}: a dashboard's data as files under data/. The
    first holds what's left after the biggest values move to the others."""
    def layout(head, parts):
        objs = [{"key": None, "merge": "head", "value": head}, *parts]
        return {f"data/page-{i}{GZ}": o for i, o in enumerate(objs, 1)}
    return encode_files(data, layout)


def render(templates, page, data):
    """The page's HTML and {published path: encoded text} for its data files. Each page's
    script runs inside dexReady(): it waits for the data files, and its names stay its own
    when base.js swaps one page for another without a reload."""
    def read(name):
        with open(os.path.join(templates, name)) as f:
            return f.read()
    page_html = read(f"{page}.html")
    # In the page itself, so the top nav draws before the data arrives.
    nav = {k: data.get(k) for k in ("page", "links", "logo")}
    if page in INLINE_PAGES:
        head, files = data, {}
        if len(dumps(data)) > INLINE_RAW_LIMIT:
            # generated_at stays readable: the routine checks it in the live page.
            head = {"generated_at": data["generated_at"], **nav, "__gz__": encode(data)}
    else:
        files = page_files(data)
        head = {**nav, "__parts__": list(files)}
    tag = '<script id="dex-page">'
    start = page_html.index(tag) + len(tag)
    end = page_html.index("</script>", start)
    page_html = page_html[:start] + "\ndexReady(function (leave) {" + page_html[start:end] + "});\n" + page_html[end:]
    blob = dumps(head).replace("</", "<\\/")
    return (page_html
            .replace("{{DEX_TITLE}}", html.escape(TITLE))
            .replace("/*__BASE_CSS__*/", read("base.css"))
            .replace("/*__BASE_JS__*/", read("base.js"))
            .replace("/*__DATA__*/null", blob)), files


def write_page(out_dir, html_text, files):
    """Write index.html and its data files into out_dir. Returns the files' published paths."""
    os.makedirs(os.path.join(out_dir, "data"), exist_ok=True)
    with open(os.path.join(out_dir, "index.html"), "w") as f:
        f.write(html_text)
    for name, text in files.items():
        with open(os.path.join(out_dir, name), "w") as f:
            f.write(text)
    return list(files)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--page", required=True, choices=sorted(BUILDERS) + ["experience", "overview"])
    ap.add_argument("--snapshot", required=True)
    ap.add_argument("--templates", required=True)
    ap.add_argument("--history", help="the page's history file; leave out on the first run")
    ap.add_argument("--out", required=True, help="writes index.html and its data files here")
    ap.add_argument("--page-history", action="append", default=[],
                    help="overview and experience: page=path to that page's history file")
    ap.add_argument("--scoring", help="experience only: a JSON file of scoring settings (default: DEX_SCORING_FILE)")
    args = ap.parse_args()
    snap = load_json(args.snapshot, None)
    if not snap or snap.get("schema") != 1:
        sys.exit("FATAL: snapshot missing or wrong schema")
    if args.page == "overview":
        data = build_overview(snap, {p: load_history(path)[0] for p, path in (x.split("=", 1) for x in args.page_history)})
    elif args.page == "experience":
        # The score reads the other pages' data, so build them too, in memory.
        hists = {p: load_history(path)[0] for p, path in (x.split("=", 1) for x in args.page_history)}
        pages = {p: BUILDERS[p](snap, hists.setdefault(p, {})) for p in BUILDERS}
        hist = load_history(args.history)[0] if args.history else {}
        path = args.scoring or SCORING_FILE
        scoring = load_scoring(path)
        data = build_experience(snap, hist, pages, hists, scoring, "file" if scoring is not None else "built-in")
    else:
        hist = load_history(args.history)[0] if args.history else {}
        data = BUILDERS[args.page](snap, hist)
    data["page"], data["links"], data["logo"] = args.page, nav_links(args.page), snap.get("org_logo")
    html_text, parts = render(args.templates, args.page, data)
    written = write_page(args.out, html_text, parts)
    if args.page != "overview":
        written += save_history(hist, os.path.join(args.out, "data"), written)
    print(f"{args.page}: html={len(html_text)}B files={written}")


if __name__ == "__main__":
    main()
