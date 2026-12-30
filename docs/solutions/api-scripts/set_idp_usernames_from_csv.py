#!/usr/bin/env python3
"""Set the IdP username on Fleet hosts from a CSV of serial numbers and users.

For each row in the CSV, this script:
  1. Finds the host in Fleet by serial number.
  2. Checks that the user exists in Fleet's IdP (SCIM) user list.
  3. Sets the host's IdP username.

It only previews by default. Nothing changes in Fleet until you add --apply.

Requirements
------------
  - Python 3.8 or later. There is nothing else to install.
  - Fleet 4.93 or later, with Fleet Premium.
  - A token for an API-only user with the global Admin role, limited to these
    endpoints:
      GET /api/v1/fleet/hosts
      GET /api/v1/fleet/scim/Users
      PUT /api/v1/fleet/hosts/:id/device_mapping
    The Maintainer role can set usernames, but can't read the IdP user list, so
    step 2 is skipped with a warning.

CSV format
----------
  The CSV needs a header row, a serial number column, and a user column. Other
  columns are ignored, so an Intune device export should work as is.

    serial,username
    5CG1234ABC,anna@example.com

  Recognized headers (capitalization doesn't matter):
    Serial: serial, serial number, serial_number, hardware_serial
    User:   username, idp_username, primary user upn, userprincipalname, upn,
            primary user email address, email, user

  For any other header, use --serial-column and --user-column.

Usage
-----
  macOS or Linux:
    export FLEET_URL="https://fleet.example.com"
    export FLEET_API_TOKEN="your-token"

  Windows PowerShell:
    $env:FLEET_URL = "https://fleet.example.com"
    $env:FLEET_API_TOKEN = "your-token"

  Then:
    # 1. Preview every row
    python3 set_idp_usernames_from_csv.py hosts.csv

    # 2. Try one host
    python3 set_idp_usernames_from_csv.py hosts.csv --serial 5CG1234ABC --apply

    # 3. Set the rest
    python3 set_idp_usernames_from_csv.py hosts.csv --apply

  On Windows, use "python" or "py" if "python3" isn't found.

What gets skipped
-----------------
  - Serials that aren't in Fleet, or that match more than one host.
  - Hosts that already have a different IdP username. Use --overwrite to replace.
  - Users that aren't in Fleet's IdP user list. Use --allow-unmatched to set the
    username anyway. The name, department, and groups stay empty.
  - Hosts on Fleet MDM that already have the right user. Setting the username
    again can resend profiles that use it.

  Right after a host migrates, Fleet can still show the user it read from the
  device, and clears it on the next refresh (up to about an hour). Those hosts
  look like they already have the right user. Run the script again later to
  catch them.

Every completed run writes the result for each row to a CSV in the current folder.
"""

import argparse
import csv
import json
import os
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

SERIAL_HEADERS = ["serial", "serial number", "serial_number", "hardware_serial"]
USER_HEADERS = [
    "username",
    "idp_username",
    "primary user upn",
    "userprincipalname",
    "upn",
    "primary user email address",
    "email",
    "user",
]

HOSTS_PER_PAGE = 50  # Fleet recommends small pages when including end users
SCIM_PER_PAGE = 100  # the most Fleet allows
WRITE_DELAY = 0.05  # seconds between changes
MAX_ATTEMPTS = 4


class FleetError(Exception):
    def __init__(self, message, status=None):
        super().__init__(message)
        self.status = status


def die(message):
    print(f"ERROR: {message}", file=sys.stderr)
    sys.exit(1)


# ---------------------------------------------------------------------------
# Fleet API
# ---------------------------------------------------------------------------


class NoRedirect(urllib.request.HTTPRedirectHandler):
    """Refuse redirects, so the API token is only sent to FLEET_URL."""

    def redirect_request(self, *args, **kwargs):
        return None


class Fleet:
    def __init__(self, url, token):
        self.url = url
        self.token = token
        self.opener = urllib.request.build_opener(NoRedirect)

    def request(self, method, path, params=None, body=None):
        url = f"{self.url}/api/v1/fleet{path}"
        if params:
            url += "?" + urllib.parse.urlencode(params)
        data = None if body is None else json.dumps(body).encode("utf-8")

        for attempt in range(1, MAX_ATTEMPTS + 1):
            req = urllib.request.Request(url, data=data, method=method)
            req.add_header("Authorization", f"Bearer {self.token}")
            req.add_header("Accept", "application/json")
            if data is not None:
                req.add_header("Content-Type", "application/json")
            try:
                with self.opener.open(req, timeout=60) as resp:
                    raw = resp.read()
                try:
                    return json.loads(raw) if raw else {}
                except ValueError:
                    raise FleetError(
                        f"{method} {path} didn't return JSON. Check FLEET_URL."
                    ) from None
            except urllib.error.HTTPError as err:
                retry = err.code == 429 or err.code >= 500
                error = FleetError(f"HTTP {err.code}{error_detail(err)}", err.code)
            except (urllib.error.URLError, OSError) as err:
                retry = True
                error = FleetError(f"could not connect: {getattr(err, 'reason', err)}")
            if not retry or attempt == MAX_ATTEMPTS:
                raise error
            time.sleep(2 ** (attempt - 1))

    def hosts(self):
        """Yield every host the token can see."""
        page = 0
        while True:
            hosts = self.request(
                "GET",
                "/hosts",
                {
                    "populate_end_users": "true",
                    "order_key": "id",
                    "per_page": HOSTS_PER_PAGE,
                    "page": page,
                },
            ).get("hosts")
            if not hosts:
                return
            yield from hosts
            page += 1

    def idp_users(self):
        """Yield every IdP user in Fleet. Needs a global admin token."""
        start = 1
        while True:
            body = self.request(
                "GET", "/scim/Users", {"startIndex": start, "count": SCIM_PER_PAGE}
            )
            users = body.get("Resources")
            if not users:
                return
            yield from users
            start += len(users)

    def set_idp_username(self, host_id, username):
        self.request(
            "PUT",
            f"/hosts/{host_id}/device_mapping",
            body={"email": username, "source": "idp"},
        )


def error_detail(err):
    """Get a readable reason out of a Fleet error response."""
    try:
        body = json.loads(err.read())
        reasons = [e.get("reason") for e in body.get("errors") or []]
        text = "; ".join(r for r in reasons if r) or body.get("message") or ""
    except Exception:
        text = ""
    return f" ({text})" if text else ""


# ---------------------------------------------------------------------------
# IdP users
# ---------------------------------------------------------------------------


class IdPUsers:
    """Matches a username or email to an IdP user, the same way Fleet does."""

    def __init__(self, users):
        self.by_username = {}
        self.by_email = {}
        for user in users:
            username = user.get("userName") or ""
            if not username:
                continue
            self.by_username[username.lower()] = username
            for email in user.get("emails") or []:
                value = (email.get("value") or "").lower()
                if value:
                    self.by_email.setdefault(value, set()).add(username)

    def __len__(self):
        return len(self.by_username)

    def match(self, value):
        key = value.lower()
        if key in self.by_username:
            return self.by_username[key]
        # Fleet doesn't link a host when two users share the email.
        usernames = self.by_email.get(key, set())
        return next(iter(usernames)) if len(usernames) == 1 else None


def load_idp_users(fleet):
    """Return IdPUsers, or None if the token isn't allowed to read them."""
    try:
        return IdPUsers(fleet.idp_users())
    except FleetError as err:
        if err.status == 403:
            return None
        raise


# ---------------------------------------------------------------------------
# CSV
# ---------------------------------------------------------------------------


def pick_column(fieldnames, wanted, known, flag):
    lookup = {(name or "").strip().lower(): name for name in fieldnames}
    for name in [wanted.strip().lower()] if wanted else known:
        if name in lookup:
            return lookup[name]
    found = ", ".join(name for name in fieldnames if name)
    if wanted:
        die(f'The CSV has no "{wanted}" column. Columns found: {found}')
    die(f"No recognized column for {flag}. Pass {flag}. Columns found: {found}")


def read_csv(path, serial_column, user_column):
    """Return a list of (serial, user) tuples in file order."""
    try:
        with open(path, newline="", encoding="utf-8-sig") as f:
            reader = csv.DictReader(f)
            if not reader.fieldnames:
                die(f"{path} is empty.")
            serial_col = pick_column(
                reader.fieldnames, serial_column, SERIAL_HEADERS, "--serial-column"
            )
            user_col = pick_column(
                reader.fieldnames, user_column, USER_HEADERS, "--user-column"
            )
            print(f'Using "{serial_col}" for serials and "{user_col}" for users.')
            return [
                ((row.get(serial_col) or "").strip(), (row.get(user_col) or "").strip())
                for row in reader
            ]
    except UnicodeDecodeError:
        die(f"{path} isn't UTF-8. In Excel, save it as CSV UTF-8 and try again.")
    except OSError as err:
        die(f"Could not read {path}: {err.strerror}")


# ---------------------------------------------------------------------------
# Hosts
# ---------------------------------------------------------------------------


def host_name(host):
    return host.get("display_name") or host.get("hostname") or f"host {host['id']}"


def current_user(host):
    """Return (username, linked). Linked means Fleet matched it to an IdP user."""
    for user in host.get("end_users") or []:
        if user.get("idp_username"):
            return user["idp_username"], bool(user.get("idp_info_updated_at"))
    return "", False


def on_fleet_mdm(host):
    return bool((host.get("mdm") or {}).get("connected_to_fleet"))


def load_hosts_by_serial(fleet):
    hosts = {}
    for host in fleet.hosts():
        serial = (host.get("hardware_serial") or "").strip().lower()
        if serial:
            hosts.setdefault(serial, {})[host["id"]] = host
    return {serial: list(matches.values()) for serial, matches in hosts.items()}


# ---------------------------------------------------------------------------
# Plan
# ---------------------------------------------------------------------------


def plan_row(serial, user, conflicts, hosts, idp_users, args):
    """Decide what to do with one row. Returns (action, detail, host, username)."""
    if not serial:
        return "SKIP", "no serial number in this row", None, user
    if re.fullmatch(r"\d(\.\d+)?E\+\d+", serial, re.IGNORECASE):
        return "SKIP", "Excel reformatted this serial. Export the CSV again", None, user
    if not user:
        return "SKIP", "no user in this row", None, user
    if serial.lower() in conflicts:
        return "SKIP", "the CSV lists different users for this serial", None, user

    matches = hosts.get(serial.lower(), [])
    if not matches:
        return "SKIP", "not in Fleet", None, user
    if len(matches) > 1:
        ids = ", ".join(str(h["id"]) for h in matches)
        return "SKIP", f"more than one host has this serial (IDs {ids})", None, user
    host = matches[0]

    username = user
    if idp_users is not None:
        match = idp_users.match(user)
        if match:
            username = match
        elif not args.allow_unmatched:
            return "SKIP", "user isn't in Fleet's IdP user list", host, user

    current, linked = current_user(host)
    if current and current.lower() != username.lower() and not args.overwrite:
        return "SKIP", f"already set to {current}", host, username
    # Off Fleet MDM, the current user can be one Fleet read from the device and
    # will clear later. The API doesn't say which, so set it to make it stick.
    if current.lower() == username.lower() and linked and on_fleet_mdm(host):
        return "DONE", "already set", host, username

    detail = f"replaces {current}" if current and current.lower() != username.lower() else ""
    return "SET", detail, host, username


def build_plan(rows, hosts, idp_users, args):
    users_by_serial = {}
    for serial, user in rows:
        if serial and user:
            users_by_serial.setdefault(serial.lower(), set()).add(user.lower())
    conflicts = {s for s, users in users_by_serial.items() if len(users) > 1}

    plan, seen = [], set()
    for serial, user in rows:
        if not serial and not user:
            continue
        key = (serial.lower(), user.lower())
        if serial and key in seen:
            continue
        seen.add(key)
        action, detail, host, username = plan_row(
            serial, user, conflicts, hosts, idp_users, args
        )
        plan.append(
            {
                "serial": serial,
                "host": host_name(host) if host else "",
                "host_id": host["id"] if host else "",
                "username": username,
                "result": action,
                "detail": detail,
            }
        )
    return plan


# ---------------------------------------------------------------------------
# Apply and check
# ---------------------------------------------------------------------------


def apply_plan(fleet, plan):
    for row in plan:
        if row["result"] != "SET":
            continue
        try:
            fleet.set_idp_username(row["host_id"], row["username"])
        except FleetError as err:
            if err.status == 401:
                raise
            row["result"], row["detail"] = "ERROR", str(err)
        print_row(row)
        time.sleep(WRITE_DELAY)


def check_results(fleet, plan, idp_checked):
    """Read the hosts back and confirm that each username saved."""
    changed = [row for row in plan if row["result"] == "SET"]
    if not changed:
        return
    print("\nChecking the results in Fleet...")
    time.sleep(2)
    hosts = {host["id"]: host for host in fleet.hosts()}
    for row in changed:
        current, linked = current_user(hosts.get(row["host_id"], {}))
        if linked and not idp_checked:
            # Fleet can match by email, and then shows the IdP username instead.
            row["detail"] = f"matched to IdP user {current}"
        elif current.lower() != row["username"].lower():
            row["result"] = "ERROR"
            row["detail"] = f"Fleet shows {current or 'no user'} after the change"
        elif not linked:
            row["result"] = "UNLINKED"
            row["detail"] = "set, but Fleet has no matching IdP user"
        if row["result"] != "SET":
            print_row(row)


# ---------------------------------------------------------------------------
# Output
# ---------------------------------------------------------------------------


def print_row(row, label=None):
    line = f"  [{label or row['result']}] {row['serial'] or '(no serial)'}"
    if row["username"]:
        line += f" -> {row['username']}"
    if row["host"]:
        line += f" on {row['host']}"
    if row["detail"]:
        line += f": {row['detail']}"
    print(line)


def write_results(plan, applied):
    kind = "results" if applied else "preview"
    path = f"idp_usernames_{kind}_{time.strftime('%Y%m%d_%H%M%S')}.csv"
    columns = ["serial", "host", "host_id", "username", "result", "detail"]
    with open(path, "w", newline="", encoding="utf-8-sig") as f:
        writer = csv.DictWriter(f, fieldnames=columns)
        writer.writeheader()
        for row in plan:
            result = row["result"]
            writer.writerow(
                {**row, "result": "WOULD SET" if result == "SET" and not applied else result}
            )
    return path


def print_summary(plan, applied):
    labels = [
        ("SET", "Set" if applied else "Would set"),
        ("UNLINKED", "Set, no matching IdP user"),
        ("DONE", "Already set"),
        ("SKIP", "Skipped"),
        ("ERROR", "Errors"),
    ]
    print()
    for result, label in labels:
        count = sum(1 for row in plan if row["result"] == result)
        if count or result in ("SET", "SKIP", "ERROR"):
            print(f"  {label + ':':<27}{count}")


# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------


def parse_args():
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    parser.add_argument("csv_file", help="CSV with a serial number and a user column")
    parser.add_argument("--apply", action="store_true", help="make the changes in Fleet")
    parser.add_argument("--serial", help="only process this serial number")
    parser.add_argument(
        "--overwrite",
        action="store_true",
        help="replace a different IdP username that's already on the host",
    )
    parser.add_argument(
        "--allow-unmatched",
        action="store_true",
        help="set usernames that aren't in Fleet's IdP user list",
    )
    parser.add_argument("--serial-column", help="header of the serial number column")
    parser.add_argument("--user-column", help="header of the user column")
    return parser.parse_args()


def get_config():
    url = os.getenv("FLEET_URL", "").strip().rstrip("/")
    token = os.getenv("FLEET_API_TOKEN", "").strip()
    if not url:
        die("FLEET_URL is not set.")
    if not token:
        die("FLEET_API_TOKEN is not set.")
    parsed = urllib.parse.urlparse(url)
    local = parsed.hostname in ("localhost", "127.0.0.1")
    if parsed.scheme != "https" and not (parsed.scheme == "http" and local):
        die("FLEET_URL must start with https://")
    return url, token


def run(args):
    fleet = Fleet(*get_config())
    rows = read_csv(args.csv_file, args.serial_column, args.user_column)
    if args.serial:
        rows = [r for r in rows if r[0].lower() == args.serial.strip().lower()]
        if not rows:
            die(f"{args.serial} isn't in {args.csv_file}.")

    print("Getting IdP users from Fleet...")
    idp_users = load_idp_users(fleet)
    if idp_users is None:
        print("  WARNING: This token can't read IdP users, so usernames aren't checked.")
        print("  Use a global admin token to check them before you apply.")
    else:
        print(f"  Found {len(idp_users)}.")

    print("Getting hosts from Fleet...")
    hosts = load_hosts_by_serial(fleet)
    print(f"  Found {sum(len(matches) for matches in hosts.values())}.\n")

    plan = build_plan(rows, hosts, idp_users, args)
    for row in plan:
        if row["result"] != "SET":
            print_row(row)
        elif not args.apply:
            print_row(row, "WOULD SET")

    if args.apply:
        try:
            apply_plan(fleet, plan)
            check_results(fleet, plan, idp_users is not None)
        except (FleetError, KeyboardInterrupt):
            print("\nStopped early. Some hosts may already be updated.", file=sys.stderr)
            print("It's safe to run the script again.", file=sys.stderr)
            raise

    print_summary(plan, args.apply)
    print(f"\nDetails: {write_results(plan, args.apply)}")
    if not args.apply:
        print("This was a preview. Nothing changed. Add --apply to make the changes.")
    return 1 if any(row["result"] == "ERROR" for row in plan) else 0


def main():
    args = parse_args()
    try:
        sys.exit(run(args))
    except FleetError as err:
        if err.status == 401:
            die("Fleet rejected the API token. Check FLEET_API_TOKEN.")
        die(str(err))
    except KeyboardInterrupt:
        sys.exit(130)


if __name__ == "__main__":
    main()
