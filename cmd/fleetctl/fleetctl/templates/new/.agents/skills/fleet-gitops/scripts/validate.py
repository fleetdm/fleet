#!/usr/bin/env python3
"""Static checks for a Fleet GitOps repository, without a Fleet server.

Usage:
  validate.py [ROOT] [--offline] [--ddf-dir DIR]
  validate.py --table NAME [--offline]

ROOT is the directory containing default.yml (default: found from the current
directory). Exit status is 1 when anything FAILs.

Needs Python 3.8+ and nothing else. YAML is parsed with PyYAML when installed,
otherwise with Ruby's YAML (ships with macOS); without either, the run FAILs
and only the checks that don't need parsed YAML run. Reference data (Fleet's
osquery schema, the Fleet-maintained app catalog, Google's Android Management
API schema) is read from the Fleet source tree when the repo is inside it,
otherwise downloaded and cached for a week under ~/.cache/fleet-gitops-skill.
--offline skips downloads.
"""

import argparse
import difflib
import glob
import json
import os
import plistlib
import re
import subprocess
import sys
import time
import urllib.request
import xml.etree.ElementTree as ET
from pathlib import Path

OSQUERY_SCHEMA_URL = "https://raw.githubusercontent.com/fleetdm/fleet/main/schema/osquery_fleet_schema.json"
FMA_CATALOG_URL = "https://raw.githubusercontent.com/fleetdm/fleet/main/ee/maintained-apps/outputs/apps.json"
ANDROID_DISCOVERY_URL = "https://androidmanagement.googleapis.com/$discovery/rest?version=v1"
CACHE_DIR = Path(os.environ.get("XDG_CACHE_HOME", Path.home() / ".cache")) / "fleet-gitops-skill"
CACHE_MAX_AGE = 7 * 24 * 3600

TOP_LEVEL_KEYS = {"name", "settings", "org_settings", "agent_options", "controls", "policies", "reports",
                  "software", "labels", "custom_host_vitals"}
DEPRECATED_TOP_LEVEL = {"queries": "reports"}
MIGRATION_GUIDE = "https://fleetdm.com/learn-more-about/fleet-5-upgrade"
# Keys that Fleet 5 removed. [] stands for every element of a list. Keep in sync with RemovedGitOpsKeys in pkg/spec.
REMOVED_KEYS = [
    "team_settings",
    "org_settings.mdm.apple_business[].macos_team",
    "org_settings.mdm.apple_business[].ios_team",
    "org_settings.mdm.apple_business[].ipados_team",
    "org_settings.mdm.apple_business[].byod_team",
    "org_settings.mdm.volume_purchasing_program[].teams",
    "org_settings.webhook_settings.failing_policies_webhook.policy_ids",
    "settings.webhook_settings.failing_policies_webhook.policy_ids",
]
KEY_ALIASES = {"apple_business": ("apple_business", "apple_business_manager")}
POLICY_PLATFORMS = {"darwin", "windows", "linux", "chrome"}
LABEL_PLATFORMS = {"darwin", "windows", "linux"}
REPORT_LOGGING = {"snapshot", "differential", "differential_ignore_removals"}
LABEL_KEYS = ("labels_include_any", "labels_include_all", "labels_exclude_any", "labels_exclude_all")
# Per item type: the label keys fleetctl accepts, and whether an include list may be paired with an exclude list.
LABEL_RULES = {
    "profile": (("labels_include_any", "labels_include_all", "labels_exclude_any"), True),
    "policy": (LABEL_KEYS, True),
    "software": (("labels_include_any", "labels_include_all", "labels_exclude_any"), False),
    "report": (("labels_include_any", "labels_include_all"), False),
}
# A policy can turn on one of these. Keep in sync with checkPolicyAutomationKeys in pkg/spec.
AUTOMATION_KEYS = ("install_software", "run_script", "resend_configuration_profile", "calendar_events_enabled",
                   "conditional_access_enabled", "webhooks_and_tickets_enabled")
PATCH_OPTIONS = ("force_patch", "patch_when_closed", "notify_before_patching", "patch_deadline")
SOFTWARE_KEYS = ("packages", "app_store_apps", "fleet_maintained_apps", "patch_deadline_settings")
PATCH_DEADLINE_DAYS = ("monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday")
PATH_KEYS = {"path", "package_path", "apple_setup_assistant", "end_user_license_agreement", "activation"}
GLOB_CHARS = set("*?[{")
SCRIPT_EXTS = {".sh", ".ps1", ".py"}
BUILTIN_LABELS = {"All Hosts", "macOS", "Ubuntu Linux", "CentOS Linux", "MS Windows", "Red Hat Linux", "All Linux",
                  "chrome", "macOS 14+ (Sonoma+)", "iOS", "iPadOS", "Fedora Linux", "Android"}
RESERVED_PROFILE_NAMES = {"Fleetd configuration", "Fleet root certificate authority (CA)", "Disk encryption",
                          "Windows OS Updates", "Fleet macOS OS Updates", "Fleet iOS OS Updates",
                          "Fleet iPadOS OS Updates", "Fleetd enroll secret"}
RESERVED_PAYLOAD_IDS = {"com.fleetdm.fleet.mdm.filevault", "com.fleetdm.fleetd.config", "com.fleetdm.caroot"}
RESERVED_PAYLOAD_TYPES = {"com.apple.MCX.FileVault2": "disk encryption is managed by controls.enable_disk_encryption",
                          "com.apple.security.FDERecoveryKeyEscrow": "recovery key escrow is managed by Fleet"}
FORBIDDEN_DECL_TYPES = {"com.apple.configuration.watch.enrollment", "com.apple.configuration.account.google",
                        "com.apple.management.server-capabilities",
                        "com.apple.configuration.management.status-subscriptions", "com.apple.configuration.package"}
FLEET_MANAGED_DECL_TYPES = {"com.apple.configuration.softwareupdate.enforcement.specific": "controls.macos_updates / ios_updates / ipados_updates / tvos_updates"}
WINDOWS_TOP_LEVEL = {"Replace", "Add", "Exec", "Atomic"}
WINDOWS_RESERVED_LOCURI = {"/Vendor/MSFT/BitLocker": "controls.enable_disk_encryption",
                           "/Vendor/MSFT/Policy/Config/Update": "controls.windows_updates",
                           "/Vendor/MSFT/RemoteWipe": "Fleet's wipe action"}
ANDROID_FORBIDDEN = {"statusReportingSettings", "applications", "appFunctions", "playStoreMode", "installAppsDisabled",
                     "uninstallAppsDisabled", "blockApplicationsEnabled", "appAutoUpdatePolicy",
                     "kioskCustomLauncherEnabled", "kioskCustomization", "persistentPreferredActivities",
                     "setupActions", "encryptionPolicy"}
ANDROID_PREMIUM = {"systemUpdate", "unifiedUpdatePolicy"}
# Fleet rejects this on upload even when an older cached schema still lists it.
ANDROID_REMOVED = "systemUpdate.allowedDaysWithoutUpdate"
SQL_ALIAS_STOPWORDS = {"where", "on", "join", "left", "right", "inner", "cross", "natural", "outer", "group", "order",
                       "limit", "union", "using", "having", "and", "or", "not", "as", "set", "when", "then", "else",
                       "end", "select", "from", "values", "intersect", "except", "with"}
# osquery bundles SQLite 3.42 (no jsonb_*), and its authorizer only allows these pragmas.
SQLITE_TABLE_FUNCTIONS = {"json_each", "json_tree", "pragma_table_info", "pragma_table_xinfo", "pragma_function_list",
                          "pragma_collation_list"}


# ---------------------------------------------------------------- reporting

class Ctx:
    def __init__(self, root, offline=False, ddf_dir=None):
        self.root = root
        self.offline = offline
        self.ddf_dir = ddf_dir
        self.findings = set()  # (level, relpath, message); a file referenced from several fleet files is checked once per reference
        self.yaml_cache = {}
        self.yaml_backend = detect_yaml_backend()
        self._schema = None
        self.schema_data = None
        self._catalog = None
        self._android = None
        self._ddf_text = None
        self.label_refs = []        # (name, relfile, what, fleet)
        self.labels_declared = {}   # fleet or "" -> {name: relfile}
        self.labels_section_seen = False
        self.profile_identifiers = {}  # identifier -> [(fleet, relfile)]
        self.profile_uuids = {}        # uuid -> [relfile]
        self.referenced = set()        # resolved paths some config file points at

    def rel(self, p):
        try:
            return str(Path(p).resolve().relative_to(self.root.resolve()))
        except ValueError:
            return str(p)

    def add(self, level, path, msg):
        self.findings.add((level, self.rel(path) if path else "", msg))

    def fail(self, path, msg):
        self.add("FAIL", path, msg)

    def warn(self, path, msg):
        self.add("WARN", path, msg)

    def info(self, path, msg):
        self.add("INFO", path, msg)

    # -- reference data, loaded lazily --------------------------------------
    def schema(self):
        if self._schema is None:
            data = load_reference(self, "osquery_fleet_schema.json", ["schema/osquery_fleet_schema.json"], OSQUERY_SCHEMA_URL)
            self.schema_data = data
            self._schema = {}
            for t in data or []:
                self._schema[t["name"]] = {
                    "platforms": set(t.get("platforms") or []),
                    "columns": {c["name"] for c in t.get("columns", [])},
                    "evented": bool(t.get("evented")),
                }
            if not self._schema:
                self.warn("", "osquery schema unavailable (offline?): table and column checks skipped")
                self._schema = False
        return self._schema or None

    def catalog(self):
        if self._catalog is None:
            data = load_reference(self, "apps.json", ["ee/maintained-apps/outputs/apps.json"], FMA_CATALOG_URL)
            self._catalog = {a["slug"]: a for a in (data or {}).get("apps", [])} if data else False
            if not self._catalog:
                self.warn("", "Fleet-maintained app catalog unavailable (offline?): slug checks skipped")
        return self._catalog or None

    def android_schemas(self):
        if self._android is None:
            data = load_reference(self, "android_discovery.json", [], ANDROID_DISCOVERY_URL)
            self._android = (data or {}).get("schemas") or False
            if not self._android:
                self.warn("", "Android Management API schema unavailable (offline?): Android key and enum checks skipped")
        return self._android or None

    def ddf_text(self):
        if self._ddf_text is None:
            chunks = []
            if self.ddf_dir:
                for f in Path(self.ddf_dir).rglob("*.xml"):
                    try:
                        chunks.append(f.read_text(errors="replace"))
                    except OSError as e:
                        self.warn(f, f"couldn't read DDF file, skipping it: {e}")
            self._ddf_text = "\n".join(chunks)
        return self._ddf_text


def load_reference(ctx, cache_name, local_candidates, url):
    """A reference file: from the Fleet source tree if we're inside it, else a week-old cache, else download."""
    for anc in [ctx.root, *ctx.root.resolve().parents]:
        for cand in local_candidates:
            p = anc / cand
            if p.is_file():
                try:
                    return json.loads(p.read_text())
                except (OSError, ValueError) as e:
                    ctx.info("", f"couldn't use {p} ({e}); trying the cache or a download instead")
    cache = CACHE_DIR / cache_name
    if cache.is_file() and time.time() - cache.stat().st_mtime < CACHE_MAX_AGE:
        try:
            return json.loads(cache.read_text())
        except ValueError as e:
            ctx.info("", f"ignoring unreadable cache file {cache} ({e}); downloading a fresh copy")
    if ctx.offline:
        return None
    try:
        with urllib.request.urlopen(url, timeout=30) as resp:
            body = resp.read()
        data = json.loads(body)
        CACHE_DIR.mkdir(parents=True, exist_ok=True)
        cache.write_bytes(body)
        return data
    except Exception as e:  # noqa: BLE001 - any network or parse failure just disables the check
        if cache.is_file():
            try:
                data = json.loads(cache.read_text())
                mtime = cache.stat().st_mtime
                date = time.strftime("%Y-%m-%d", time.localtime(mtime))
                days = int((time.time() - mtime) // 86400)
                ctx.warn("", f"using cached {cache_name} from {date} ({days} days old); download failed: {e}")
                return data
            except ValueError as e2:
                ctx.info("", f"stale cache file {cache} is unreadable too ({e2})")
        ctx.info("", f"couldn't download {url}: {e}")
        return None


# ---------------------------------------------------------------- YAML

def detect_yaml_backend():
    try:
        import yaml  # noqa: F401
        return "pyyaml"
    except ImportError:
        pass  # PyYAML is optional; Ruby's YAML (bundled with macOS) is the fallback below
    try:
        subprocess.run(["ruby", "-ryaml", "-e", "1"], check=True, capture_output=True, timeout=20)
        return "ruby"
    except (OSError, subprocess.SubprocessError):
        return None


def parse_yaml(text, backend):
    if backend == "pyyaml":
        import yaml
        return yaml.safe_load(text)
    if backend == "ruby":
        # safe_load: the repo under validation may be an untrusted branch, and plain data is all we need.
        script = ("require 'yaml'; require 'json'; require 'date'; "
                  "d = YAML.safe_load(STDIN.read, permitted_classes: [Date, Time, Symbol], aliases: true); "
                  "puts JSON.generate(d)")
        out = subprocess.run(["ruby", "-e", script], input=text, capture_output=True, text=True, timeout=60)
        if out.returncode != 0:
            raise ValueError(out.stderr.strip().splitlines()[0] if out.stderr.strip() else "ruby YAML parse failed")
        return json.loads(out.stdout) if out.stdout.strip() else None
    raise RuntimeError("no YAML parser available")


def load_yaml_file(ctx, path):
    key = str(Path(path).resolve())
    if key in ctx.yaml_cache:
        return ctx.yaml_cache[key]
    data = None
    try:
        text = Path(path).read_text()
        data = parse_yaml(text, ctx.yaml_backend)
        if looks_like_unquoted_time(text):
            pass  # reported by the field checks, which see the parsed int
    except (OSError, ValueError, RuntimeError) as e:
        ctx.fail(path, f"YAML doesn't parse: {e}")
    except Exception as e:  # noqa: BLE001 - PyYAML raises its own hierarchy
        ctx.fail(path, f"YAML doesn't parse: {str(e).splitlines()[0]}")
    ctx.yaml_cache[key] = data
    return data


def looks_like_unquoted_time(text):
    return re.search(r"^\s*auto_update_window_(start|end):\s*\d{1,2}:\d{2}\s*$", text, re.M) is not None


# ---------------------------------------------------------------- helpers

def expand_braces(pattern):
    """fleetctl globs with doublestar, which supports {a,b}; Python's glob doesn't."""
    m = re.search(r"\{([^{}]*)\}", pattern)
    if not m:
        return [pattern]
    return [p for alt in m.group(1).split(",") for p in expand_braces(pattern[:m.start()] + alt + pattern[m.end():])]


def resolve_refs(ctx, src, entry, what="entry"):
    """Resolve an entry's path:/paths: against the file that contains it. Returns existing Paths."""
    base = Path(src).parent
    out = []
    if "path" in entry and "paths" in entry:
        ctx.fail(src, f"{what} has both 'path' and 'paths'; use one")
    p = entry.get("path")
    if p is not None:
        if not isinstance(p, str) or not p:
            ctx.fail(src, f"{what}: 'path' must be a non-empty string")
        elif p.startswith("$"):
            ctx.info(src, f"{what}: path {p} is an environment variable; not resolved")
        elif GLOB_CHARS & set(p):
            ctx.fail(src, f"{what}: 'path: {p}' contains glob characters; use 'paths:' for patterns")
        else:
            full = (base / p)
            if full.is_file():
                out.append(full.resolve())
                ctx.referenced.add(full.resolve())
            else:
                ctx.fail(src, f"{what}: path {p} doesn't exist (resolved relative to this file: {ctx.rel(full)})")
    g = entry.get("paths")
    if g is not None:
        if not isinstance(g, str) or not g:
            ctx.fail(src, f"{what}: 'paths' must be a non-empty glob string")
        else:
            matches = sorted({m for pat in expand_braces(g) for m in glob.glob(str(base / pat), recursive=True) if Path(m).is_file()})
            if not matches:
                # fleetctl accepts an empty glob; scaffolded repos rely on it for folders that aren't populated yet.
                ctx.info(src, f"{what}: paths glob {g} matches no files yet")
            out.extend(Path(m).resolve() for m in matches)
            ctx.referenced.update(Path(m).resolve() for m in matches)
    return out


ARTIFACT_DIRS = {"policies", "reports", "queries", "labels", "software", "scripts", "configuration-profiles",
                 "declaration-profiles", "enrollment-profiles", "managed-app-configurations", "icons"}
ARTIFACT_EXTS = {".yml", ".yaml", ".sh", ".ps1", ".py", ".mobileconfig", ".json", ".xml", ".png"}


def report_unreferenced(ctx):
    """Artifact files no config file points at do nothing; say so, since a stray copy is a common source of 'I changed it but nothing happened'."""
    config = {p.resolve() for p in config_files(ctx.root)}
    for f in sorted(ctx.root.rglob("*")):
        if not f.is_file() or f.suffix.lower() not in ARTIFACT_EXTS or f.resolve() in config or f.resolve() in ctx.referenced:
            continue
        parts = set(f.relative_to(ctx.root).parts[:-1])
        # Tool and VCS directories (.git, .github, .agents, .claude, .cursor, .contour, ...) hold their own scripts.
        if any(part.startswith(".") or part == "node_modules" for part in parts):
            continue
        if not parts & ARTIFACT_DIRS:
            continue
        ctx.info(f, "not referenced by any config file (directly or through a paths: glob); it does nothing until it is")


def expand_items(ctx, src, items, section):
    """A section list may mix inline items and path/paths references to files holding lists of items."""
    out = []
    if items is None:
        return out
    if not isinstance(items, list):
        ctx.fail(src, f"'{section}' must be a list")
        return out
    for it in items:
        if not isinstance(it, dict):
            ctx.fail(src, f"'{section}' entries must be mappings, got {type(it).__name__}")
            continue
        if "path" in it or "paths" in it:
            opts = {k: v for k, v in it.items() if k not in ("path", "paths")}
            for f in resolve_refs(ctx, src, it, section):
                data = load_yaml_file(ctx, f)
                if data is None:
                    continue
                entries = data if isinstance(data, list) else [data]
                for e in entries:
                    if not isinstance(e, dict):
                        ctx.fail(f, f"{section} file entries must be mappings")
                        continue
                    if "path" in e or "paths" in e:
                        ctx.fail(f, f"nested path references aren't supported in {section} files")
                        continue
                    out.append((e, f, opts))
        else:
            out.append((it, src, {}))
    return out


def walk_paths(ctx, src, node, what="file"):
    """Resolve every path-like key anywhere under node, relative to src. Catches controls, org_settings, package files."""
    if isinstance(node, dict):
        for k, v in node.items():
            if k in PATH_KEYS and isinstance(v, str):
                if v.startswith("$") or v.startswith("http://") or v.startswith("https://"):
                    continue
                resolve_refs(ctx, src, {"path": v}, f"{what} '{k}'")
            elif k == "paths" and isinstance(v, str):
                resolve_refs(ctx, src, {"paths": v}, f"{what} '{k}'")
            else:
                walk_paths(ctx, src, v, what)
    elif isinstance(node, list):
        for v in node:
            walk_paths(ctx, src, v, what)


def check_label_keys(ctx, src, item, what, fleet, kind):
    allowed, mix = LABEL_RULES[kind]
    lists = {}
    for key in LABEL_KEYS:
        v = item.get(key)
        if v is None:
            continue
        if key not in allowed:
            ctx.fail(src, f"{what}: '{key}' isn't supported on a {kind}; use {' or '.join(allowed)}")
        elif not isinstance(v, list) or not all(isinstance(x, str) for x in v):
            ctx.fail(src, f"{what}: '{key}' must be a list of label names")
        elif v:
            lists[key] = v
    inc = [k for k in lists if k.startswith("labels_include")]
    exc = [k for k in lists if k.startswith("labels_exclude")]
    if len(inc) > 1:
        ctx.fail(src, f"{what}: only one of labels_include_all or labels_include_any is allowed")
    if len(exc) > 1:
        ctx.fail(src, f"{what}: only one of labels_exclude_any or labels_exclude_all is allowed")
    if inc and exc and not mix:
        ctx.fail(src, f"{what}: only one of {', '.join(allowed)} is allowed")
    overlap = {n for k in inc for n in lists[k]} & {n for k in exc for n in lists[k]}
    if overlap:
        ctx.fail(src, f"{what}: label(s) {sorted(overlap)} appear in both an include and an exclude list")
    for names in lists.values():
        for name in names:
            ctx.label_refs.append((name, ctx.rel(src), what, fleet))


def check_platform(ctx, src, item, what, allowed, required=False):
    p = item.get("platform")
    if p is None or p == "":
        if required:
            ctx.warn(src, f"{what}: no 'platform'; the query will run on every platform")
        return set()
    if not isinstance(p, str):
        ctx.fail(src, f"{what}: 'platform' must be a string such as darwin, windows, linux")
        return set()
    parts = {x.strip() for x in p.split(",") if x.strip()}
    bad = parts - allowed
    if bad:
        ctx.fail(src, f"{what}: unknown platform(s) {sorted(bad)}; allowed: {sorted(allowed)}")
    return parts - bad


# ---------------------------------------------------------------- osquery SQL

def strip_sql(sql):
    sql = re.sub(r"--[^\n]*", " ", sql)
    sql = re.sub(r"/\*.*?\*/", " ", sql, flags=re.S)
    sql = re.sub(r"'(?:[^']|'')*'", "''", sql)
    sql = re.sub(r'"(?:[^"]|"")*"', '""', sql)
    return sql


def move_table_function_args(s):
    """Move SQLite table-valued function arguments to the end of s.

    A call's parentheses would end the comma-separated source list, hiding the sources after it. Keeping the
    arguments means a subquery inside them is still checked. The ";" separators keep an argument from reading as an
    alias of the query's last source."""
    call = re.compile(r"(?i)\b(?:" + "|".join(SQLITE_TABLE_FUNCTIONS) + r")\s*\(")
    args = []
    while True:
        m = call.search(s)
        if not m:
            return s + "".join(" ; " + a for a in args)
        depth = 0
        for end in range(m.end() - 1, len(s)):
            depth += {"(": 1, ")": -1}.get(s[end], 0)
            if depth == 0:
                break
        args.append(s[m.end():end])
        s = s[:m.end() - 1] + " " + s[end + 1:]


def extract_tables(sql):
    """Return {table_name: {aliases}} for every FROM/JOIN source that isn't a CTE, subquery, or SQLite table-valued function."""
    s = move_table_function_args(strip_sql(sql))
    # A CTE may have a column list and a VALUES body: setting(name, guid) AS (VALUES ...). Requiring the body keyword
    # keeps named windows (WINDOW w AS (PARTITION BY ...)) out.
    ctes = {m.group(1).lower() for m in re.finditer(
        r"(?i)\b([a-z_][a-z0-9_]*)(?:\s*\([^()]*\))?\s+AS\s*(?:NOT\s+)?(?:MATERIALIZED\s*)?\(\s*(?:SELECT|VALUES|WITH)\b", s)}
    tables = {}
    # A keyword can't be an alias, or the JOIN in "FROM a JOIN b" would be consumed and b never checked.
    alias_re = r"(?:\s+(?:AS\s+)?(?!(?:" + "|".join(sorted(SQL_ALIAS_STOPWORDS)) + r")\b)([a-z_][a-z0-9_]*))?"
    pattern = re.compile(r"(?i)\b(FROM|JOIN)\s+([a-z_][a-z0-9_]*)" + alias_re
                         + r"((?:\s*,\s*[a-z_][a-z0-9_]*" + alias_re + r")*)")
    for m in pattern.finditer(s):
        sources = [(m.group(2), m.group(3))]
        for extra in re.finditer(r",\s*([a-z_][a-z0-9_]*)" + alias_re, m.group(4) or "", re.I):
            sources.append((extra.group(1), extra.group(2)))
        for name, alias in sources:
            name = name.lower()
            if name in ctes or name in SQLITE_TABLE_FUNCTIONS:
                continue
            tables.setdefault(name, set())
            if alias:
                tables[name].add(alias.lower())
    return tables


def check_query(ctx, src, what, sql, platforms, is_policy=False):
    schema = ctx.schema()
    if not isinstance(sql, str) or not sql.strip():
        ctx.fail(src, f"{what}: 'query' is empty")
        return
    if schema is None:
        return
    tables = extract_tables(sql)
    if not tables:
        if not re.search(r"(?i)\bselect\b", sql):
            ctx.fail(src, f"{what}: query doesn't look like SQL")
        return
    targets = platforms or {"darwin", "windows", "linux"}
    alias_to_table = {}
    for name, aliases in tables.items():
        t = schema.get(name)
        if t is None:
            hint = difflib.get_close_matches(name, schema.keys(), n=2)
            ctx.fail(src, f"{what}: table '{name}' isn't in Fleet's osquery schema" + (f" (did you mean {', '.join(hint)}?)" if hint else ""))
            continue
        alias_to_table[name] = name
        for a in aliases:
            alias_to_table[a] = name
        missing = sorted(p for p in targets if p not in t["platforms"])
        if missing:
            level = ctx.fail if platforms else ctx.warn
            level(src, f"{what}: table '{name}' isn't available on {', '.join(missing)}"
                  + ("" if platforms else " (set 'platform' to where this query should run)")
                  + f"; it exists on {', '.join(sorted(t['platforms']))}")
        if t["evented"] and is_policy:
            ctx.warn(src, f"{what}: '{name}' is an evented table; policies see only events buffered since the last run")
    for m in re.finditer(r"\b([a-z_][a-z0-9_]*)\.([a-z_][a-z0-9_]*)\b", strip_sql(sql), re.I):
        qual, col = m.group(1).lower(), m.group(2).lower()
        t = alias_to_table.get(qual)
        if t and col not in schema[t]["columns"] and col != "rowid":
            hint = difflib.get_close_matches(col, schema[t]["columns"], n=2)
            ctx.fail(src, f"{what}: column '{col}' isn't in table '{t}'" + (f" (did you mean {', '.join(hint)}?)" if hint else ""))


# ---------------------------------------------------------------- profiles

def neutralize_placeholders(text):
    return re.sub(r"\$\{?[A-Z][A-Z0-9_]*\}?|%[A-Za-z]+%", "AAAA", text)


def check_mobileconfig(ctx, f, entry_name, fleet):
    raw = f.read_bytes()
    text = raw.decode("utf-8", "replace")
    try:
        pl = plistlib.loads(raw)
    except Exception:  # noqa: BLE001
        try:
            pl = plistlib.loads(neutralize_placeholders(text).encode())
            ctx.info(f, "contains $VARIABLE or %placeholder% values; parsed with them neutralized")
        except Exception as e:  # noqa: BLE001
            ctx.fail(f, f"not a valid XML plist: {str(e).splitlines()[0]}")
            return None
    if not isinstance(pl, dict):
        ctx.fail(f, "top level of a .mobileconfig must be a dict")
        return None
    if pl.get("PayloadType") != "Configuration":
        ctx.fail(f, f"top-level PayloadType must be 'Configuration' (got {pl.get('PayloadType')!r})")
    for k in ("PayloadIdentifier", "PayloadUUID", "PayloadDisplayName"):
        if not pl.get(k):
            ctx.fail(f, f"top-level {k} is missing")
    if "PayloadVersion" not in pl:
        ctx.warn(f, "top-level PayloadVersion is missing (use 1)")
    ident = pl.get("PayloadIdentifier")
    name = entry_name or pl.get("PayloadDisplayName")
    if ident in RESERVED_PAYLOAD_IDS:
        ctx.fail(f, f"PayloadIdentifier {ident} is reserved by Fleet")
    if name in RESERVED_PROFILE_NAMES:
        ctx.fail(f, f"profile name {name!r} is reserved by Fleet")
    if "$FLEET_SECRET_" in text:
        ctx.info(f, "references $FLEET_SECRET_; fleetctl gitops --dry-run skips this profile")
    content = pl.get("PayloadContent")
    if not isinstance(content, list) or not content:
        ctx.warn(f, "PayloadContent is empty; this profile configures nothing")
        content = []
    for i, p in enumerate(content):
        if not isinstance(p, dict):
            ctx.fail(f, f"PayloadContent[{i}] isn't a dict")
            continue
        for k in ("PayloadType", "PayloadIdentifier", "PayloadUUID"):
            if k not in p:
                ctx.fail(f, f"PayloadContent[{i}] ({p.get('PayloadType', '?')}) is missing {k}")
        if "PayloadVersion" not in p:
            ctx.warn(f, f"PayloadContent[{i}] ({p.get('PayloadType', '?')}) is missing PayloadVersion; Apple's spec requires it (use 1)")
        pt = p.get("PayloadType")
        if pt in RESERVED_PAYLOAD_TYPES:
            ctx.fail(f, f"PayloadContent[{i}] uses {pt}: {RESERVED_PAYLOAD_TYPES[pt]}")
        if p.get("PayloadIdentifier") in RESERVED_PAYLOAD_IDS:
            ctx.fail(f, f"PayloadContent[{i}] PayloadIdentifier {p.get('PayloadIdentifier')} is reserved by Fleet")
    if ident:
        ctx.profile_identifiers.setdefault(ident, []).append((fleet, ctx.rel(f)))
    for u in [pl.get("PayloadUUID")] + [p.get("PayloadUUID") for p in content if isinstance(p, dict)]:
        if u:
            ctx.profile_uuids.setdefault(u, []).append(ctx.rel(f))
    return name


def check_declaration(ctx, f, entry_name, fleet):
    try:
        d = json.loads(f.read_text())
    except (OSError, ValueError) as e:
        ctx.fail(f, f"not valid JSON: {e}")
        return None
    if not isinstance(d, dict):
        ctx.fail(f, "a declaration must be a JSON object")
        return None
    for k in ("Type", "Identifier", "Payload"):
        if k not in d:
            ctx.fail(f, f"declaration is missing '{k}'")
    t = d.get("Type", "")
    if t in FORBIDDEN_DECL_TYPES:
        ctx.fail(f, f"declaration type {t} is rejected by Fleet")
    elif t in FLEET_MANAGED_DECL_TYPES:
        ctx.fail(f, f"declaration type {t} is managed by Fleet; use {FLEET_MANAGED_DECL_TYPES[t]}")
    elif t and not t.startswith(("com.apple.configuration.", "com.apple.management.", "com.apple.asset.")):
        ctx.fail(f, f"declaration type {t} isn't a configuration, management, or asset declaration (activations are built by Fleet)")
    ident = d.get("Identifier", "")
    if isinstance(ident, str):
        if len(ident.encode()) > 64:
            ctx.fail(f, "Identifier is longer than 64 bytes; devices reject it at delivery")
        if ident and "." not in ident:
            ctx.warn(f, f"Identifier {ident!r} isn't reverse-DNS; follow the repo's identifier prefix")
        if ident:
            ctx.profile_identifiers.setdefault(ident, []).append((fleet, ctx.rel(f)))
    if "ServerToken" in d:
        ctx.warn(f, "ServerToken is set by Fleet; remove it")
    if not isinstance(d.get("Payload"), dict) or not d.get("Payload"):
        ctx.warn(f, "Payload is empty; this declaration configures nothing")
    return entry_name or f.stem


def local(tag):
    return tag.split("}", 1)[-1]


def check_windows_profile(ctx, f, entry_name, fleet):
    text = f.read_text(errors="replace")
    try:
        root = ET.fromstring("<fleet-wrapper>" + text + "</fleet-wrapper>")
    except ET.ParseError as e:
        ctx.fail(f, f"not well-formed XML: {e}")
        return None
    tops = [local(c.tag) for c in root]
    if not tops:
        ctx.fail(f, "no SyncML commands found; expected top-level <Replace>, <Add>, <Exec>, or <Atomic>")
    bad = sorted({t for t in tops if t not in WINDOWS_TOP_LEVEL})
    if bad:
        ctx.fail(f, f"unsupported top-level element(s) {bad}; Fleet accepts <Replace>, <Add>, <Exec>, <Atomic> (no root element)")
    if "$FLEET_SECRET_" in text:
        ctx.info(f, "references $FLEET_SECRET_; fleetctl gitops --dry-run skips this profile")
    uris = []
    for item in root.iter():
        if local(item.tag) != "Item":
            continue
        loc = None
        for el in item.iter():
            if local(el.tag) == "LocURI":
                loc = (el.text or "").strip()
        has_format = any(local(el.tag) == "Format" for el in item.iter())
        has_data = any(local(el.tag) == "Data" for el in item.iter())
        if loc is None:
            ctx.fail(f, "an <Item> has no <Target><LocURI>")
            continue
        uris.append(loc)
        if not loc.startswith("./"):
            ctx.fail(f, f"LocURI {loc} must start with './' (e.g. ./Device/Vendor/MSFT/...)")
        if "../" in loc:
            ctx.fail(f, f"LocURI {loc} contains '../'")
        for reserved, owner in WINDOWS_RESERVED_LOCURI.items():
            if reserved.lower() in loc.lower():
                ctx.fail(f, f"LocURI {loc} targets a node Fleet manages; use {owner}")
        if not has_format:
            ctx.warn(f, f"<Item> for {loc} has no <Meta><Format>; set it to the node's DDF DFFormat (int, chr, bool, b64)")
        if not has_data:
            ctx.warn(f, f"<Item> for {loc} has no <Data>")
    ddf = ctx.ddf_text()
    if ddf:
        for loc in uris:
            node = loc.rsplit("/", 1)[-1]
            if f"<NodeName>{node}</NodeName>" not in ddf:
                ctx.fail(f, f"LocURI {loc}: node '{node}' not found in the DDF files under {ctx.ddf_dir}")
    return entry_name or f.stem


def check_android_profile(ctx, f, entry_name, fleet):
    try:
        d = json.loads(f.read_text())
    except (OSError, ValueError) as e:
        ctx.fail(f, f"not valid JSON: {e}")
        return None
    if not isinstance(d, dict):
        ctx.fail(f, "an Android profile must be a JSON object (a subset of the Policy resource)")
        return None
    if not d:
        ctx.fail(f, "profile is empty")
    for k in d:
        if k in ANDROID_FORBIDDEN:
            ctx.fail(f, f"'{k}' is rejected by Fleet (managed elsewhere or unsupported)")
        elif k in ANDROID_PREMIUM:
            ctx.warn(f, f"'{k}' needs Fleet Premium")
    if isinstance(d.get("systemUpdate"), dict) and "allowedDaysWithoutUpdate" in d["systemUpdate"]:
        ctx.fail(f, f"'{ANDROID_REMOVED}' is no longer supported by Android; Fleet rejects it")
    schemas = ctx.android_schemas()
    if schemas and "Policy" in schemas:
        check_android_values(ctx, f, d, "Policy", schemas, top=True, path="")
    return entry_name or f.stem


def check_android_values(ctx, f, obj, schema_name, schemas, top, path):
    props = schemas.get(schema_name, {}).get("properties", {})
    for k, v in obj.items():
        here = f"{path}.{k}" if path else k
        if not top and here == ANDROID_REMOVED:
            continue
        p = props.get(k)
        if p is None:
            if top and (k in ANDROID_FORBIDDEN or k in ANDROID_PREMIUM):
                continue
            if top:
                ctx.fail(f, f"'{here}' isn't a field of the Android Policy resource; Fleet rejects unknown top-level keys")
            else:
                ctx.fail(f, f"'{here}' isn't a field of {schema_name}; Google drops unknown nested keys silently")
            continue
        enum = p.get("enum") or (p.get("items") or {}).get("enum")
        if enum:
            values = v if isinstance(v, list) else [v]
            for val in values:
                if val not in enum:
                    hint = difflib.get_close_matches(str(val), enum, n=1, cutoff=0.5)
                    ctx.fail(f, f"'{here}': {val!r} isn't an allowed value" + (f" (did you mean {hint[0]}?)" if hint else ""))
        ptype = p.get("type")
        if ptype == "boolean" and not isinstance(v, bool):
            ctx.fail(f, f"'{here}' must be true or false")
        elif ptype == "string" and not isinstance(v, str):
            ctx.fail(f, f"'{here}' must be a string")
        elif ptype == "integer" and (not isinstance(v, int) or isinstance(v, bool)):
            ctx.fail(f, f"'{here}' must be an integer")
        elif ptype == "array" and not isinstance(v, list):
            ctx.fail(f, f"'{here}' must be a list")
        ref = p.get("$ref") or (p.get("items") or {}).get("$ref")
        if ref:
            children = v if isinstance(v, list) else [v]
            for child in children:
                if isinstance(child, dict):
                    check_android_values(ctx, f, child, ref, schemas, top=False, path=here)


# ---------------------------------------------------------------- sections

class FleetState:
    def __init__(self, name, role, src):
        self.name = name
        self.role = role  # global | fleet | unassigned
        self.src = src
        self.scripts = set()         # resolved paths
        self.package_files = set()   # resolved paths
        self.package_hashes = set()
        self.fma_slugs = set()
        self.app_store_ids = set()
        self.profile_names = {}      # name -> relfile
        self.policy_names = {}
        self.report_names = {}


def check_controls(ctx, fs, controls):
    src = fs.src
    if controls is None:
        return
    if not isinstance(controls, dict):
        ctx.fail(src, "'controls' must be a mapping")
        return
    walk_paths(ctx, src, {k: v for k, v in controls.items() if k not in ("scripts", "apple_settings", "macos_settings", "windows_settings", "android_settings")}, "controls")
    scripts = controls.get("scripts")
    if isinstance(scripts, list):
        for entry in scripts:
            if not isinstance(entry, dict):
                ctx.fail(src, "controls.scripts entries must be mappings with path or paths")
                continue
            for f in resolve_refs(ctx, src, entry, "controls.scripts"):
                if f.suffix not in SCRIPT_EXTS:
                    ctx.fail(src, f"controls.scripts: {ctx.rel(f)} must be a .sh, .ps1, or .py file")
                elif f.suffix == ".sh" and not f.read_text(errors="replace").startswith("#!"):
                    ctx.warn(f, "shell script has no shebang; add one (for example #!/bin/sh)")
                fs.scripts.add(f)
    elif scripts is not None:
        ctx.fail(src, "controls.scripts must be a list")
    for key, kind in (("apple_settings", "apple"), ("macos_settings", "apple"), ("windows_settings", "windows"), ("android_settings", "android")):
        section = controls.get(key)
        if not isinstance(section, dict):
            continue
        walk_paths(ctx, src, {k: v for k, v in section.items() if k != "configuration_profiles"}, f"controls.{key}")
        profiles = section.get("configuration_profiles")
        if profiles is None:
            continue
        if not isinstance(profiles, list):
            ctx.fail(src, f"controls.{key}.configuration_profiles must be a list")
            continue
        for entry in profiles:
            if not isinstance(entry, dict):
                ctx.fail(src, f"controls.{key}.configuration_profiles entries must be mappings")
                continue
            what = f"controls.{key}.configuration_profiles"
            check_label_keys(ctx, src, entry, what, fs.name, "profile")
            if "name" in entry and "paths" in entry:
                ctx.fail(src, f"{what}: 'name' can't be combined with a 'paths' glob")
            if "activation" in entry:
                resolve_refs(ctx, src, {"path": entry["activation"]}, f"{what} activation")
            for f in resolve_refs(ctx, src, entry, what):
                name = None
                ext = f.suffix.lower()
                if kind == "apple" and ext == ".mobileconfig":
                    name = check_mobileconfig(ctx, f, entry.get("name"), fs.name)
                elif kind == "apple" and ext == ".json":
                    name = check_declaration(ctx, f, entry.get("name"), fs.name)
                elif kind == "windows" and ext == ".xml":
                    name = check_windows_profile(ctx, f, entry.get("name"), fs.name)
                elif kind == "android" and ext == ".json":
                    name = check_android_profile(ctx, f, entry.get("name"), fs.name)
                else:
                    ctx.fail(src, f"{what}: {ctx.rel(f)} has the wrong extension for {kind} ({ext})")
                if name:
                    if name in fs.profile_names:
                        ctx.fail(src, f"profile name {name!r} is used twice in this fleet ({fs.profile_names[name]} and {ctx.rel(f)}); names must be unique per fleet across platforms")
                    fs.profile_names[name] = ctx.rel(f)


def check_software(ctx, fs, software):
    src = fs.src
    if software is None:
        return
    if fs.role == "global":
        ctx.fail(src, "'software' can't be set in default.yml; software is configured per fleet")
        return
    if not isinstance(software, dict):
        ctx.fail(src, "'software' must be a mapping")
        return
    unknown = set(software) - set(SOFTWARE_KEYS)
    if unknown:
        ctx.fail(src, f"unknown software key(s) {sorted(unknown)}; allowed: {', '.join(SOFTWARE_KEYS)}")
    check_patch_deadline_settings(ctx, src, software.get("patch_deadline_settings"))

    packages = software.get("packages")
    if isinstance(packages, list):
        for entry in packages:
            if not isinstance(entry, dict):
                ctx.fail(src, "software.packages entries must be mappings")
                continue
            what = "software.packages"
            check_label_keys(ctx, src, entry, what, fs.name, "software")
            check_bool(ctx, src, entry, "self_service", what)
            check_bool(ctx, src, entry, "setup_experience", what)
            if "icon" in entry:
                walk_paths(ctx, src, {"icon": entry["icon"]}, what)
            for f in resolve_refs(ctx, src, entry, what):
                if f.suffix in SCRIPT_EXTS:
                    fs.package_files.add(f)
                    if "install_script" in entry:
                        ctx.fail(src, f"{what}: {f.name} is itself the install script; 'install_script' doesn't apply to script-only packages")
                    walk_paths(ctx, src, {k: v for k, v in entry.items() if k in ("uninstall_script", "post_install_script", "pre_install_query")}, what)
                    if "display_name" not in entry:
                        ctx.warn(src, f"{what}: script-only package {f.name} has no display_name; the file name will be shown")
                    continue
                if f.suffix not in (".yml", ".yaml"):
                    ctx.fail(src, f"{what}: {ctx.rel(f)} must be a package .yml or a .sh/.ps1/.py script")
                    continue
                fs.package_files.add(f)
                data = load_yaml_file(ctx, f)
                if data is None:
                    continue
                if isinstance(data, dict):
                    ctx.fail(f, f"The single package format in \"{ctx.rel(f)}\" is not available anymore. What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade")
                    continue
                pkgs = data if isinstance(data, list) else [data]
                for pkg in pkgs:
                    if not isinstance(pkg, dict):
                        ctx.fail(f, "package entries must be mappings")
                        continue
                    check_package(ctx, f, pkg, fs)
    elif packages is not None:
        ctx.fail(src, "software.packages must be a list")

    for item, isrc, opts in expand_items(ctx, src, software.get("app_store_apps"), "software.app_store_apps"):
        merged = {**opts, **item}
        what = f"software.app_store_apps {merged.get('app_store_id', '?')}"
        aid = merged.get("app_store_id")
        if not isinstance(aid, str) or not aid:
            ctx.fail(isrc, f"{what}: app_store_id must be a quoted string (for example \"361285480\" or \"com.android.chrome\")")
        plat = merged.get("platform")
        if plat is not None and plat not in {"darwin", "ios", "ipados", "tvos", "android"}:
            ctx.fail(isrc, f"{what}: platform must be darwin, ios, ipados, tvos, or android")
        key = (str(aid), plat)
        if key in fs.app_store_ids:
            ctx.fail(isrc, f"{what}: listed twice for platform {plat or 'all'}")
        fs.app_store_ids.add(key)
        check_label_keys(ctx, isrc, merged, what, fs.name, "software")
        check_bool(ctx, isrc, merged, "self_service", what)
        check_bool(ctx, isrc, merged, "setup_experience", what)
        check_categories(ctx, isrc, merged, what)
        if merged.get("auto_update_enabled"):
            if plat not in (None, "ios", "ipados", "tvos"):
                ctx.fail(isrc, f"{what}: auto_update_enabled is only supported for ios, ipados, and tvos apps")
            for k in ("auto_update_window_start", "auto_update_window_end"):
                v = merged.get(k)
                if not isinstance(v, str) or not re.fullmatch(r"\d{2}:\d{2}", v):
                    ctx.fail(isrc, f"{what}: {k} must be a quoted \"HH:MM\" string when auto_update_enabled is true (got {v!r})")
        walk_paths(ctx, isrc, {k: v for k, v in item.items() if k in ("icon", "configuration")}, what)

    seen_slugs = {}
    for item, isrc, opts in expand_items(ctx, src, software.get("fleet_maintained_apps"), "software.fleet_maintained_apps"):
        merged = {**opts, **item}
        slug = merged.get("slug")
        what = f"software.fleet_maintained_apps {slug!r}"
        if not isinstance(slug, str) or "/" not in slug:
            ctx.fail(isrc, f"{what}: slug must look like <app>/darwin or <app>/windows")
            continue
        if slug in seen_slugs:
            ctx.fail(isrc, f"{what}: listed twice in this fleet")
        seen_slugs[slug] = isrc
        fs.fma_slugs.add(slug)
        catalog = ctx.catalog()
        if catalog is not None and slug not in catalog:
            hint = difflib.get_close_matches(slug, catalog.keys(), n=3, cutoff=0.6)
            ctx.fail(isrc, f"{what}: not in the Fleet-maintained app catalog" + (f" (closest: {', '.join(hint)})" if hint else ""))
        v = merged.get("version")
        if v is not None and not isinstance(v, str):
            ctx.fail(isrc, f"{what}: version must be a quoted string (got {v!r}; YAML read it as {type(v).__name__})")
        elif isinstance(v, str) and not re.fullmatch(r"\^?\d+(\.\d+)*[A-Za-z0-9.+-]*", v):
            ctx.warn(isrc, f"{what}: version {v!r} doesn't look like a version or ^major constraint")
        check_label_keys(ctx, isrc, merged, what, fs.name, "software")
        check_bool(ctx, isrc, merged, "self_service", what)
        check_bool(ctx, isrc, merged, "setup_experience", what)
        check_categories(ctx, isrc, merged, what)
        walk_paths(ctx, isrc, {k: v for k, v in item.items() if k in ("install_script", "uninstall_script", "post_install_script", "pre_install_query", "icon")}, what)


def unquoted_hhmm(value, backend):
    """fleetctl reads an unquoted 17:00 as a string, but YAML 1.1 reads it as a base-60 int: 17*60 in PyYAML (only
    with a nonzero first digit) and 17*3600 in Ruby. Return the H:MM it came from, or None for a plain number."""
    if not isinstance(value, int) or isinstance(value, bool) or value < 0:
        return None
    if backend == "ruby":
        if value % 60:
            return None
        value //= 60
    elif value < 60:
        return None
    h, m = divmod(value, 60)
    return f"{h}:{m:02d}" if h <= 23 else None


def patch_deadline_error(days, tm, backend):
    """Return the first error fleet.ValidatePatchDeadlineSettings would report, or None."""
    if days is None or days == []:
        return '"days" must include at least one day.'
    if not isinstance(days, list):
        return '"days" must be a list of days, for example ["monday", "wednesday"].'
    seen = set()
    for day in days:
        if not isinstance(day, str) or day not in PATCH_DEADLINE_DAYS:
            options = ", ".join(f'"{d}"' for d in PATCH_DEADLINE_DAYS[:-1])
            return (f'"days" includes an invalid value "{"null" if day is None else day}". '
                    f'Options are {options}, and "{PATCH_DEADLINE_DAYS[-1]}".')
        if day in seen:
            return f'"days" includes "{day}" more than once.'
        seen.add(day)
    tm = unquoted_hhmm(tm, backend) or tm
    if tm is None or tm == "":
        return '"time" is required.'
    if not isinstance(tm, str):
        return '"time" must be wrapped in quotes, for example "17:00".'
    hm = re.fullmatch(r"(\d{1,2}):(\d{2})", tm)
    if not hm or int(hm.group(1)) > 23 or int(hm.group(2)) > 59:
        return '"time" must be in HH:MM (24-hour) format, for example "17:00".'
    return None


def check_patch_deadline_settings(ctx, src, settings):
    what = "software.patch_deadline_settings"
    if settings is None:  # fleetctl reads null as unset
        return
    if not isinstance(settings, dict):
        ctx.fail(src, f"{what} must be a mapping with 'days' and 'time'")
        return
    for k in sorted(set(settings) - {"days", "time"}):
        ctx.fail(src, f"{what}: unknown key '{k}'")
    err = patch_deadline_error(settings.get("days"), settings.get("time"), ctx.yaml_backend)
    if err:
        ctx.fail(src, f"{what}: {err}")


def check_package(ctx, f, pkg, fs):
    url = pkg.get("url")
    h = pkg.get("hash_sha256")
    if not url and not h:
        ctx.fail(f, "package needs 'url' or 'hash_sha256'")
    if h is not None:
        if not isinstance(h, str) or not re.fullmatch(r"[0-9a-f]{64}", h):
            ctx.fail(f, "hash_sha256 must be 64 lowercase hex characters")
        else:
            fs.package_hashes.add(h)
    if isinstance(url, str) and not url.startswith("$"):
        if not re.match(r"https?://", url):
            ctx.fail(f, f"url {url!r} isn't an http(s) URL")
        lower = url.split("?", 1)[0].lower()
        if (lower.endswith(".exe") or lower.endswith(".tar.gz")) and not (pkg.get("install_script") and pkg.get("uninstall_script")):
            ctx.fail(f, f"{Path(lower).name}: .exe and .tar.gz packages require both install_script and uninstall_script")
    if pkg.get("always_download") and h:
        ctx.fail(f, "always_download can't be combined with hash_sha256")
    for k in LABEL_KEYS:
        if k in pkg:
            ctx.fail(f, f"'{k}' belongs on the fleet file's packages entry, not in the package file")
    for k in ("self_service", "setup_experience", "categories"):
        if k in pkg:
            ctx.fail(f, f"'{k}' belongs on the fleet file's packages entry, not in the package file")
    walk_paths(ctx, f, pkg, "package")


def check_bool(ctx, src, item, key, what):
    if key in item and not isinstance(item[key], bool):
        ctx.fail(src, f"{what}: '{key}' must be true or false")


# fleetctl gitops replaces $VAR and ${VAR} in YAML values before parsing.
def is_env_var_placeholder(value):
    return isinstance(value, str) and re.fullmatch(r"\$\{?[A-Z][A-Z0-9_]*\}?", value) is not None


def check_bool_null_or_placeholder(ctx, src, item, key, what):
    value = item.get(key)
    # fleetctl gitops reads null as unset.
    if value is None or isinstance(value, bool) or is_env_var_placeholder(value):
        return
    ctx.fail(src, f"{what}: '{key}' must be true or false")


def check_categories(ctx, src, item, what):
    c = item.get("categories")
    if c is not None and (not isinstance(c, list) or not all(isinstance(x, str) for x in c)):
        ctx.fail(src, f"{what}: 'categories' must be a list of names")


def check_labels(ctx, fs, labels):
    src = fs.src
    if labels is None:
        return
    ctx.labels_section_seen = True
    if fs.role == "unassigned":
        ctx.fail(src, "'labels' can't be set in unassigned.yml")
        return
    scope = "" if fs.role == "global" else fs.name
    declared = ctx.labels_declared.setdefault(scope, {})
    for item, isrc, opts in expand_items(ctx, src, labels, "labels"):
        name = item.get("name")
        what = f"label {name!r}"
        if not isinstance(name, str) or not name:
            ctx.fail(isrc, "label needs a 'name'")
            continue
        if not name.isascii():
            ctx.fail(isrc, f"{what}: label names must be ASCII (no emoji or accented letters)")
        if name in BUILTIN_LABELS:
            ctx.fail(isrc, f"{what}: this name is a built-in label")
        for other_scope, names in ctx.labels_declared.items():
            if name in names:
                ctx.fail(isrc, f"{what}: already declared in {names[name]}; label names are unique across the instance")
        declared[name] = ctx.rel(isrc)
        mtype = item.get("label_membership_type", "dynamic")
        if mtype not in ("dynamic", "manual", "host_vitals"):
            ctx.fail(isrc, f"{what}: label_membership_type must be dynamic, manual, or host_vitals")
        present = [k for k in ("query", "hosts", "criteria") if k in item]
        if len(present) > 1:
            ctx.fail(isrc, f"{what}: only one of query, hosts, criteria is allowed (got {present})")
        if mtype == "dynamic" and "query" not in item:
            ctx.fail(isrc, f"{what}: a dynamic label needs a 'query'")
        if mtype == "manual" and "query" in item:
            ctx.fail(isrc, f"{what}: a manual label can't have a 'query'")
        if mtype == "host_vitals" and not isinstance(item.get("criteria"), dict):
            ctx.fail(isrc, f"{what}: a host_vitals label needs 'criteria' with vital and value")
        if "hosts" in item and isinstance(item["hosts"], list):
            for h in item["hosts"]:
                if not isinstance(h, str):
                    ctx.fail(isrc, f"{what}: host identifiers must be quoted strings (got {h!r})")
        desc = item.get("description")
        if isinstance(desc, str) and len(desc) > 255:
            ctx.warn(isrc, f"{what}: description is {len(desc)} characters; fleetctl rejects more than 255")
        if "platform" in item and mtype != "dynamic":
            ctx.fail(isrc, f"{what}: 'platform' is only supported for dynamic labels")
        platforms = check_platform(ctx, isrc, item, what, LABEL_PLATFORMS)
        if "query" in item:
            check_query(ctx, isrc, what, item["query"], platforms)


def check_policies(ctx, fs, policies):
    src = fs.src
    if policies is None:
        return
    for item, isrc, opts in expand_items(ctx, src, policies, "policies"):
        if any(k in opts for k in LABEL_KEYS):
            ctx.warn(src, "labels on a 'policies' path entry don't apply; put labels_include_* on each policy in the file")
        name = item.get("name")
        what = f"policy {name!r}"
        if not isinstance(name, str) or not name:
            ctx.fail(isrc, "policy needs a 'name'")
            continue
        if name in fs.policy_names:
            ctx.fail(isrc, f"{what}: name already used in this fleet ({fs.policy_names[name]})")
        fs.policy_names[name] = ctx.rel(isrc)
        for k in ("description", "resolution"):
            if not item.get(k):
                ctx.warn(isrc, f"{what}: no '{k}'")
        check_bool(ctx, isrc, item, "critical", what)
        check_label_keys(ctx, isrc, item, what, fs.name, "policy")
        is_patch = item.get("type") == "patch"
        if "type" in item and item.get("type") not in ("patch", "dynamic"):
            ctx.fail(isrc, f"{what}: 'type' must be 'patch', 'dynamic', or omitted")
        for k in PATCH_OPTIONS:
            check_bool_null_or_placeholder(ctx, isrc, item, k, what)
        options = [k for k in PATCH_OPTIONS if item.get(k) is True]
        if is_patch:
            slug = item.get("fleet_maintained_app_slug")
            if not isinstance(slug, str):
                ctx.fail(isrc, f"{what}: a patch policy needs 'fleet_maintained_app_slug'")
            elif fs.role == "fleet" and slug not in fs.fma_slugs:
                ctx.fail(isrc, f"{what}: {slug} isn't in this fleet's software.fleet_maintained_apps")
            if item.get("query"):
                ctx.warn(isrc, f"{what}: patch policies generate their own query; 'query' is ignored")
            if len(options) > 1:
                ctx.fail(isrc, f"{what}: only one of force_patch, patch_when_closed, notify_before_patching, or patch_deadline can be set to true")
            inst = item.get("install_software")
            if inst is False:
                if len(options) == 1:
                    ctx.fail(isrc, f"{what}: if {options[0]} is true, install_software can't be set to false")
                ctx.warn(isrc, f"{what}: 'install_software' is deprecated on patch policies")
            elif inst is not None:
                if "force_patch" in options:
                    ctx.fail(isrc, f"{what}: if force_patch is true, install_software can't be set")
                ctx.warn(isrc, f"{what}: 'install_software' is deprecated on patch policies; use '{options[0] if options else 'force_patch'}' instead")
            if item.get("notify_before_patching") is True and slug and not str(slug).endswith("/darwin"):
                ctx.fail(isrc, f"{what}: notify_before_patching is macOS-only")
            if item.get("patch_deadline") is True and slug and not str(slug).endswith("/darwin"):
                ctx.fail(isrc, f"{what}: patch_deadline is macOS-only")
        else:
            if options:
                ctx.fail(isrc, f"{what}: {options[0]} is only supported for patch policies ('type: patch')")
            platforms = check_platform(ctx, isrc, item, what, POLICY_PLATFORMS, required=True)
            if "query" not in item:
                ctx.fail(isrc, f"{what}: needs a 'query'")
            else:
                check_query(ctx, isrc, what, item["query"], platforms, is_policy=True)
        # A blank profile name means no profile, like a key set to false.
        automations = [k for k in AUTOMATION_KEYS if (item[k].strip() if isinstance(item.get(k), str) else item.get(k))]
        if len(automations) > 1:
            ctx.fail(isrc, f"{what}: a policy can only have one automation, but it sets {', '.join(automations)}")
        fleet_only = [k for k in automations if k != "webhooks_and_tickets_enabled"]
        if fs.role == "global" and fleet_only:
            ctx.fail(isrc, f"{what}: {fleet_only} only work on policies in a fleet file, not in default.yml")
        rs = item.get("run_script")
        if rs is not None:
            if not isinstance(rs, dict) or not isinstance(rs.get("path"), str):
                ctx.fail(isrc, f"{what}: run_script must be a mapping with 'path'")
            else:
                for f in resolve_refs(ctx, isrc, rs, f"{what} run_script"):
                    if fs.role != "global" and f not in fs.scripts:
                        ctx.fail(isrc, f"{what}: run_script {ctx.rel(f)} must also be listed under this fleet's controls.scripts")
        inst = item.get("install_software")
        if inst is not None and not is_patch:
            if not isinstance(inst, dict):
                ctx.fail(isrc, f"{what}: install_software must be a mapping with one of package_path, fleet_maintained_app_slug, app_store_id, hash_sha256")
            else:
                keys = [k for k in ("package_path", "fleet_maintained_app_slug", "app_store_id", "hash_sha256") if k in inst]
                if len(keys) != 1:
                    ctx.fail(isrc, f"{what}: install_software needs exactly one of package_path, fleet_maintained_app_slug, app_store_id, hash_sha256 (got {keys})")
                if "package_path" in inst:
                    for f in resolve_refs(ctx, isrc, {"path": inst["package_path"]}, f"{what} install_software"):
                        if fs.role != "global" and f not in fs.package_files:
                            ctx.fail(isrc, f"{what}: install_software package {ctx.rel(f)} must also be listed under this fleet's software.packages")
                if "fleet_maintained_app_slug" in inst and fs.role != "global" and inst["fleet_maintained_app_slug"] not in fs.fma_slugs:
                    ctx.fail(isrc, f"{what}: install_software slug {inst['fleet_maintained_app_slug']} isn't in this fleet's software.fleet_maintained_apps")
                if "app_store_id" in inst and fs.role != "global" and str(inst["app_store_id"]) not in {a for a, _ in fs.app_store_ids}:
                    ctx.fail(isrc, f"{what}: install_software app_store_id {inst['app_store_id']} isn't in this fleet's software.app_store_apps")
                if "hash_sha256" in inst and fs.role != "global" and inst["hash_sha256"] not in fs.package_hashes:
                    ctx.warn(isrc, f"{what}: install_software hash {inst['hash_sha256']} doesn't match a package file in this fleet")
        rcp = item.get("resend_configuration_profile")
        if rcp is not None and fs.role != "global" and rcp not in fs.profile_names:
            ctx.fail(isrc, f"{what}: resend_configuration_profile {rcp!r} isn't a profile name in this fleet's controls (known: {sorted(fs.profile_names)[:8]})")


def check_reports(ctx, fs, reports):
    src = fs.src
    if reports is None:
        return
    if fs.role == "unassigned":
        ctx.fail(src, "'reports' can't be set in unassigned.yml")
        return
    for item, isrc, opts in expand_items(ctx, src, reports, "reports"):
        merged = {**opts, **item}
        name = item.get("name")
        what = f"report {name!r}"
        if not isinstance(name, str) or not name:
            ctx.fail(isrc, "report needs a 'name'")
            continue
        if not name.isascii():
            ctx.fail(isrc, f"{what}: report names must be ASCII (no emoji or accented letters)")
        if name in fs.report_names:
            ctx.fail(isrc, f"{what}: name already used in this fleet ({fs.report_names[name]})")
        fs.report_names[name] = ctx.rel(isrc)
        platforms = check_platform(ctx, isrc, item, what, POLICY_PLATFORMS, required=True)
        if "query" not in item:
            ctx.fail(isrc, f"{what}: needs a 'query'")
        else:
            check_query(ctx, isrc, what, item["query"], platforms)
        interval = item.get("interval")
        if interval is None or interval == 0:
            ctx.warn(isrc, f"{what}: no 'interval'; the report never runs on a schedule")
        elif not isinstance(interval, int) or isinstance(interval, bool) or interval < 0:
            ctx.fail(isrc, f"{what}: interval must be a number of seconds")
        logging = item.get("logging")
        if logging is not None and logging not in REPORT_LOGGING:
            ctx.fail(isrc, f"{what}: logging must be one of {sorted(REPORT_LOGGING)}")
        for k in ("observer_can_run", "automations_enabled", "discard_data"):
            check_bool(ctx, isrc, item, k, what)
        check_label_keys(ctx, isrc, merged, what, fs.name, "report")


def check_settings(ctx, fs, data):
    src = fs.src
    if fs.role == "global":
        org = data.get("org_settings")
        if not isinstance(org, dict):
            ctx.fail(src, "default.yml needs an 'org_settings' mapping")
        else:
            walk_paths(ctx, src, org, "org_settings")
            if "software" in data:
                pass  # reported by check_software
    else:
        if "org_settings" in data:
            ctx.fail(src, "'org_settings' only belongs in default.yml; fleet files use 'settings'")
    if "agent_options" in data:
        if fs.role == "unassigned":
            ctx.fail(src, "'agent_options' can't be set in unassigned.yml")
        walk_paths(ctx, src, {"agent_options": data["agent_options"]}, "agent_options")
    chv = data.get("custom_host_vitals")
    if chv is not None:
        if fs.role != "global":
            ctx.fail(src, "'custom_host_vitals' can only be set in default.yml")
        elif not isinstance(chv, list) or not all(isinstance(x, dict) and isinstance(x.get("name"), str) for x in chv):
            ctx.fail(src, "'custom_host_vitals' must be a list of {name: ...}")


# ---------------------------------------------------------------- driver

def find_root(start):
    start = Path(start).resolve()
    if (start / "default.yml").is_file():
        return start
    for anc in start.parents:
        if (anc / "default.yml").is_file():
            return anc
    found = []
    for depth in range(1, 5):
        for p in start.glob("/".join(["*"] * depth) + "/default.yml"):
            if any(part in (".git", "node_modules", "vendor") for part in p.parts):
                continue
            found.append(p.parent)
    if len(found) == 1:
        return found[0]
    if len(found) > 1:
        with_fleets = [f for f in found if (f / "fleets").is_dir() or (f / "teams").is_dir()]
        if len(with_fleets) == 1:
            return with_fleets[0]
        sys.exit("Several default.yml found; pass the GitOps root explicitly:\n  " + "\n  ".join(str(f) for f in found))
    sys.exit(f"No default.yml found under {start}; pass the GitOps root (the directory containing default.yml).")


def config_files(root):
    files = []
    if (root / "default.yml").is_file():
        files.append(root / "default.yml")
    for sub in ("fleets", "teams"):
        files.extend(sorted((root / sub).glob("*.yml")))
        files.extend(sorted((root / sub).glob("*.yaml")))
    for extra in ("no-team.yml", "unassigned.yml"):
        if (root / extra).is_file():
            files.append(root / extra)
    return files



def check_removed_keys(ctx, src, data):
    for removed in REMOVED_KEYS:
        if has_key_path(data, removed.split(".")):
            ctx.fail(src, f'The "{removed}" key is not available anymore. What to use instead: {MIGRATION_GUIDE}')


def has_key_path(data, parts):
    """True if the dot-separated path exists in data; a trailing [] on a part means every element of that list."""
    name, is_list = (parts[0][:-2], True) if parts[0].endswith("[]") else (parts[0], False)
    for key in KEY_ALIASES.get(name, (name,)):
        if not isinstance(data, dict) or key not in data:
            continue
        value = data[key]
        if len(parts) == 1 and not is_list:
            return True
        if is_list:
            if isinstance(value, list) and len(parts) > 1 and any(has_key_path(item, parts[1:]) for item in value):
                return True
        elif has_key_path(value, parts[1:]):
            return True
    return False

def run_checks(ctx):
    files = config_files(ctx.root)
    if not ctx.yaml_backend:
        ctx.fail("", "no YAML parser (install PyYAML: pip install pyyaml, or Ruby); YAML-level checks skipped")
        for f in files:
            regex_only_checks(ctx, f)
        return
    fleet_names = {}
    states = []
    for src in files:
        data = load_yaml_file(ctx, src)
        if data is None:
            if src.exists() and not src.read_text().strip():
                ctx.fail(src, "file is empty")
            continue
        if not isinstance(data, dict):
            ctx.fail(src, "top level must be a mapping")
            continue
        check_removed_keys(ctx, src, data)
        for settings_key in ("org_settings", "settings"):
            ref = data.get(settings_key)
            ref_path = ref.get("path") if isinstance(ref, dict) else None
            if isinstance(ref_path, str) and ref_path.startswith("$"):
                ctx.info(src, f"{settings_key}: path {ref_path} is an environment variable; not resolved, removed-key checks skipped")
            elif isinstance(ref_path, str):
                ref_file = Path(src).parent / ref_path
                ref_data = load_yaml_file(ctx, ref_file) if ref_file.is_file() else None
                if isinstance(ref_data, dict):
                    check_removed_keys(ctx, ref_file, {settings_key: ref_data})
        for k in list(data):
            if k in DEPRECATED_TOP_LEVEL:
                ctx.warn(src, f"'{k}' is deprecated; use '{DEPRECATED_TOP_LEVEL[k]}'")
                data[DEPRECATED_TOP_LEVEL[k]] = data.pop(k)
        unknown = set(data) - TOP_LEVEL_KEYS
        if unknown:
            ctx.fail(src, f"unknown top-level key(s) {sorted(unknown)}; allowed: {sorted(TOP_LEVEL_KEYS)}")
        base = src.name
        if base == "no-team.yml":
            ctx.fail(src, f"no-team.yml was removed in Fleet 5. Use unassigned.yml instead. See {MIGRATION_GUIDE}")
        if "org_settings" in data:
            role, name = "global", "(global)"
            if "name" in data or "settings" in data:
                ctx.fail(src, "'org_settings' can't be combined with 'name' or 'settings'")
            if base != "default.yml":
                ctx.warn(src, "org_settings found outside default.yml; CI usually only applies default.yml")
        elif "name" in data:
            name = data["name"]
            if not isinstance(name, str) or not name.strip():
                ctx.fail(src, "'name' must be a non-empty string")
                name = base
            role = "unassigned" if name.strip().lower() == "unassigned" else "fleet"
            if role == "unassigned" and base != "unassigned.yml":
                ctx.fail(src, "a fleet named 'Unassigned' must live in fleets/unassigned.yml")
            if role == "fleet" and base == "unassigned.yml":
                ctx.fail(src, f"{base} must have name: Unassigned")
            if name.strip().lower() == "no team":
                ctx.fail(src, f"name: No team was removed in Fleet 5. Use name: Unassigned instead. See {MIGRATION_GUIDE}")
            if role == "fleet":
                if name in fleet_names:
                    ctx.fail(src, f"fleet name {name!r} is also used by {fleet_names[name]}")
                fleet_names[name] = ctx.rel(src)
        else:
            ctx.fail(src, "file needs either 'org_settings' (default.yml) or 'name' (a fleet file)")
            continue
        fs = FleetState(name, role, src)
        states.append(fs)
        check_settings(ctx, fs, data)
        check_labels(ctx, fs, data.get("labels"))
        check_controls(ctx, fs, data.get("controls"))
        check_software(ctx, fs, data.get("software"))
        check_policies(ctx, fs, data.get("policies"))
        check_reports(ctx, fs, data.get("reports"))
    resolve_label_refs(ctx)
    report_unreferenced(ctx)
    for ident, uses in ctx.profile_identifiers.items():
        per_fleet = {}
        for fleet, rf in uses:
            per_fleet.setdefault(fleet, []).append(rf)
        for fleet, rfs in per_fleet.items():
            if len(set(rfs)) > 1:
                ctx.fail(rfs[0], f"identifier {ident} is used by {len(set(rfs))} profiles in fleet {fleet!r} ({', '.join(sorted(set(rfs)))}); devices treat them as the same profile")
    for u, rfs in ctx.profile_uuids.items():
        if len(set(rfs)) > 1:
            ctx.warn(sorted(set(rfs))[0], f"PayloadUUID {u} is reused across {', '.join(sorted(set(rfs)))}; generate a fresh UUID per payload")


def resolve_label_refs(ctx):
    global_labels = ctx.labels_declared.get("", {})
    for name, rf, what, fleet in ctx.label_refs:
        if name in BUILTIN_LABELS:
            ctx.fail(rf, f"{what}: '{name}' is a built-in label and can't be referenced; use 'platform' instead")
            continue
        if name in global_labels or name in ctx.labels_declared.get(fleet, {}):
            continue
        if not ctx.labels_section_seen:
            ctx.warn(rf, f"{what}: label '{name}' isn't declared in this repo; if labels are managed in the Fleet UI, confirm it exists there")
        else:
            known = [n for names in ctx.labels_declared.values() for n in names]
            hint = difflib.get_close_matches(name, known, n=2, cutoff=0.6)
            ctx.fail(rf, f"{what}: label '{name}' isn't declared in any labels: section" + (f" (did you mean {', '.join(repr(h) for h in hint)}?)" if hint else ""))


def regex_only_checks(ctx, src):
    text = src.read_text(errors="replace")
    base = src.parent
    for m in re.finditer(r"^\s*-?\s*(path|package_path):\s*([^\s#]+)", text, re.M):
        p = m.group(2).strip("'\"")
        if p.startswith("$"):
            continue
        if not (base / p).exists():
            ctx.fail(src, f"'{m.group(1)}: {p}' doesn't exist (relative to this file)")
    for m in re.finditer(r"^\s*(version|app_store_id|auto_update_window_start|auto_update_window_end):\s*(\d[\d.:]*)\s*$", text, re.M):
        ctx.fail(src, f"'{m.group(1)}: {m.group(2)}' must be quoted so YAML keeps it a string")


def print_table(name, offline=False):
    ctx = Ctx(Path.cwd(), offline=offline)
    schema = ctx.schema()
    for level, _, msg in ctx.findings:
        print(f"{level:4} {msg}", file=sys.stderr)
    if not schema:
        sys.exit("osquery schema unavailable")
    t = schema.get(name)
    if not t:
        hint = difflib.get_close_matches(name, schema.keys(), n=5)
        sys.exit(f"no table named {name!r}" + (f"; close matches: {', '.join(hint)}" if hint else ""))
    entry = next(x for x in ctx.schema_data if x["name"] == name)
    print(f"{name}  platforms: {', '.join(sorted(t['platforms']))}  evented: {t['evented']}")
    print(f"  {entry.get('description', '').strip()}")
    print(f"  https://fleetdm.com/tables/{name}")
    for c in entry.get("columns", []):
        flags = []
        if c.get("required"):
            flags.append("required")
        if c.get("platforms"):
            flags.append("on " + ",".join(c["platforms"]))
        print(f"  - {c['name']} ({c.get('type', '?')}){' [' + ', '.join(flags) + ']' if flags else ''}: {c.get('description', '').strip()}")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("root", nargs="?", default=".", help="GitOps root (directory containing default.yml)")
    ap.add_argument("--offline", action="store_true", help="never download reference data")
    ap.add_argument("--ddf-dir", help="directory of Microsoft DDF XML files to check Windows LocURI node names against")
    ap.add_argument("--table", help="print an osquery table's platforms and columns, then exit")
    args = ap.parse_args()
    if args.table:
        print_table(args.table, offline=args.offline)
        return 0
    root = find_root(args.root)
    ctx = Ctx(root, offline=args.offline, ddf_dir=args.ddf_dir)
    run_checks(ctx)
    order = {"FAIL": 0, "WARN": 1, "INFO": 2}
    counts = {"FAIL": 0, "WARN": 0, "INFO": 0}
    for level, rel, msg in sorted(ctx.findings, key=lambda x: (order[x[0]], x[1], x[2])):
        counts[level] += 1
        print(f"{level:4} {rel + ': ' if rel else ''}{msg}")
    files = config_files(root)
    print(f"\nChecked {len(files)} config file(s) under {root} (YAML parser: {ctx.yaml_backend or 'none'}): "
          f"{counts['FAIL']} FAIL, {counts['WARN']} WARN, {counts['INFO']} INFO")
    return 1 if counts["FAIL"] else 0


if __name__ == "__main__":
    sys.exit(main())
