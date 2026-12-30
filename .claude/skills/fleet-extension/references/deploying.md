# Deploying a standalone extension

For extensions you ship yourself. A table merged into fleetd needs none of this.

There are three ways:

- **Fleet's update server**: publish `extensions/<name>` targets to your own TUF server, and list them under `extensions` in agent options. fleetd downloads and updates them, and labels can target hosts. It needs Fleet Premium and a [custom update server](https://fleetdm.com/docs/configuration/agent-configuration#extensions).
- **Your own list**, by setting `extensions_autoload` to its path in `command_line_flags`. You still install the binary. It can't be combined with the `extensions` key.
- **osquery's default list**, with a script or package. That's the rest of this page, and it needs no agent options.

When agent options have `extensions` for a host, fleetd points osquery at its own list, and the default one isn't read.

## Install it yourself

osquery starts every program listed in its `extensions.load` file. **Use osquery's own default path, not the one in the orbit folder:**

| | List | A good place for the binary |
|---|---|---|
| macOS | `/var/osquery/extensions.load` | `/var/fleet/extensions/<name>.ext` |
| Linux | `/etc/osquery/extensions.load` | `/opt/fleet-extensions/<name>.ext` |
| Windows | `C:\Program Files\osquery\extensions.load` | `C:\Program Files\osquery\extensions\<name>.ext.exe` |

fleetd owns `/opt/orbit/extensions.load` (`C:\Program Files\Orbit\extensions.load`). If agent options have no extensions for a host, it empties that file and restarts, so an extension listed there disappears (`ExtensionRunner` in `orbit/pkg/update/flag_runner.go`). Some older guides still use that path.

Before it runs a file, osquery checks that it:

- is named `*.ext` (`*.ext.exe` on Windows)
- is owned by root, and executable
- can't be written by group or others, and isn't in a folder like `/tmp`
- on Windows, has an ACL where only SYSTEM and Administrators can write to the file *and its folder*. A folder created under `C:\` inherits permissions that fail this. Turn off inheritance

A script for Fleet (macOS or Linux):

```bash
#!/bin/bash
set -euo pipefail
umask 022
name=<name>
sha256=<sha256 of the binary>
url="https://example.com/$name.ext"          # pin a version, not "latest"

case "$(uname -s)" in
Darwin) dir=/var/fleet/extensions; list=/var/osquery/extensions.load; group=wheel ;;
Linux) dir=/opt/fleet-extensions; list=/etc/osquery/extensions.load; group=root ;;
esac
install -d -o root -g "$group" -m 755 "$dir" "$(dirname "$list")"

tmp="$(mktemp "$dir/.$name.XXXXXX")"          # same disk, so the mv below is atomic
trap 'rm -f "$tmp"' EXIT
curl -fsSL --retry 3 -o "$tmp" "$url"
if command -v shasum >/dev/null; then sum="$(shasum -a 256 "$tmp")"; else sum="$(sha256sum "$tmp")"; fi
[ "${sum%% *}" = "$sha256" ] || { echo "checksum doesn't match" >&2; exit 1; }
chown "root:$group" "$tmp" && chmod 755 "$tmp"
mv -f "$tmp" "$dir/$name.ext"                 # don't cp over a program that's running

# Keep other extensions, and drop older entries for this one (<name>.ext, <name>-1.2.ext): two copies conflict.
{ grep -vE "/$name(-v?[0-9][^/]*)?\.ext$" "$list" 2>/dev/null || true; echo "$dir/$name.ext"; } >"$list.new"
chmod 644 "$list.new" && mv -f "$list.new" "$list"

# osquery reads the list when it starts. This script is a child of orbit, so restart it later, from outside.
case "$(uname -s)" in
Darwin) nohup /bin/sh -c 'sleep 10; launchctl kickstart -k system/com.fleetdm.orbit' >/dev/null 2>&1 & ;;
Linux) systemd-run --on-active=10 systemctl restart orbit ;;
esac
```

On Windows, also:

- Stop the `Fleet osquery` service and end the old `<name>.ext.exe` process before you replace the file. A running program is locked.
- Write `extensions.load` as ASCII. PowerShell 5's `>` and `Out-File` write UTF-16, which osquery can't read.
- A script that Fleet runs can't stop the service it's running under. Use a scheduled task for that step.
- [install-windows-yellowkey-extension.ps1](https://github.com/allenhouchins/fleet-extensions/tree/main/windows_yellowkey) is a complete example with the ACLs.

Sign and notarize a macOS binary if people will download it in a browser. One installed by root with `curl` or a package isn't quarantined. Sign Windows binaries if you use application control.

**To uninstall**, take the line out of the list, restart, and then delete the file.

## Check that it loaded

```sql
SELECT 1 FROM osquery_registry WHERE registry = 'table' AND name = '<table>' AND active = 1;
```

Make it a policy to find the hosts that don't have it, and a label with the same query to target the reports that use the table. Hosts without the table return an error for them. Fleet's editor will say it doesn't recognize the table, which is expected: it only knows tables in Fleet's schema.

## Troubleshooting

Work down the list. The first three cover most cases.

| Symptom | Cause |
|---|---|
| `no such table`, and nothing in the log about the extension | The list is at the wrong path (often the orbit one), or osquery hasn't restarted. On Windows, check the file's encoding |
| `Extension binary has unsafe permissions` | Owner, mode, or parent folder. `ls -le` or `icacls` for the file and every folder above it |
| The process starts and exits right away | It doesn't accept `--verbose`, `--timeout`, or `--interval`. Run it with `--socket x --verbose` and read the error |
| `Registry item X conflicts with another item` | The name is taken by osquery, fleetd, or an `auto_table_construction` entry. The whole extension is rejected |
| `bad CPU type`, `exec format error` | Wrong architecture |
| It stopped working after a fleetd update | fleetd now ships a table with that name. Remove your extension |
| Works for you, no rows from Fleet | Root's home, environment, or session. See [Covering every user](table-code.md#covering-every-user) |
| `Extension call failed: No more data to read` | It crashed. Look for a panic |

Logs: `/var/log/orbit/orbit.stderr.log` on macOS, `journalctl -u orbit` on Linux, `C:\Windows\System32\config\systemprofile\AppData\Local\FleetDM\Orbit\Logs\` on Windows. To see the loader's decisions, run `sudo orbit shell -- --extension <path> --verbose`.
