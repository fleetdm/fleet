## 1.66.0 (Dec 31, 2026)

* **Breaking change:** Changed the `sofa_security_release_info` and `sofa_unpatched_cves` tables to no longer fetch the feed from the URL in a `WHERE url = ...` constraint. To use a SOFA feed mirror, set the `MACADMINS_SOFA_FEED_URL` environment variable on fleetd's `orbit` process. Reports that use `url` to point at a mirror return no rows until it's set.

* Added Windows zero-touch setup. When fleetd is installed for it during Windows setup, the Windows sign-in screen shows Fleet's sign-in page and setup experience, then lets the end user choose a password for their new local account.
  * Moved the Windows MDM enrollment to the SYSTEM account, so deleting a user profile can't unenroll the device.
  * Removed the account that `unattend.xml` creates once it's no longer needed.
  * Added a check for fleetd updates before the sign-in page shows. Later updates wait until setup is done, so they don't restart fleetd in the middle of setup.
  * Added Ctrl+Shift+X to go back to the normal Windows sign-in screen.
  * Added support for going through zero-touch again after a device reset from Fleet. fleetd keeps a copy of itself in `C:\Recovery\AutoApply` and reinstalls from it during Windows setup. A reset that keeps the device's user accounts ("Keep my files") sets the device up without zero-touch.

* Added the `mcp_servers`, `go_modules`, and `terraform_providers` tables on macOS, Windows, and Linux.

* Added the `macadmins_osquery_extension_version` column to the `orbit_info` table, with the version of the Mac Admins osquery extension built into fleetd.

* Added reporting of an Entra-signed device token on Windows when Microsoft Entra conditional access is enabled, using the Entra SSO cookie of the user logged in to Windows.

* Changed the `crowdstrike_falcon` table on macOS to return a row with `sensor_loaded` = `false`, instead of an error, when the Falcon system extension is active but the sensor isn't loaded. Policies that check `sensor_loaded = 'true'` now fail on those hosts instead of reporting no result, which can trigger policy automations.

* Changed the `mdm` table to return an error if `/usr/bin/profiles` fails to run, instead of reporting the host as not enrolled. Fleet now keeps the host's MDM status unchanged in that case.

* Changed Fleet Desktop to ping Fleet every minute instead of every 10 seconds, and to show the offline indicator after about 5 minutes without reaching Fleet instead of about 1 minute. While the offline indicator shows, Fleet Desktop pings every 10 seconds, so the indicator clears quickly once Fleet is reachable again. It then shows the last status it fetched and refreshes it on its regular schedule. Selecting **My device** refreshes it immediately.

* Reduced Fleet Desktop's requests when Fleet enables desktop notifications over the WebSocket transport. While fleetd is connected, Fleet Desktop doesn't ping Fleet. It fetches its summary as soon as Fleet notifies fleetd of a change, and otherwise about every 10 minutes by default (between 5 and 15 minutes) instead of every 5 minutes. While an MDM migration is pending, it still fetches every 5 minutes.

* Updated fleetd on Windows to keep an idle computer from going to sleep while setup experience software installs, for up to 3 hours. Before, sleep paused the installs.

* Required osquery to present a per-start client certificate to Orbit's local HTTP signing proxy when `--fleet-managed-host-identity-certificate` is enabled.

* Improved file permissions of fleetd configuration files on Windows.

* Fixed fleetd losing osquery connectivity to Fleet when `certs.pem` was missing from the Orbit root directory. fleetd now restores the embedded CA bundle on startup.

* Fixed the `tcc_access` table not returning user-level permissions on macOS 27. User-level rows for the logged-in user are now read with `tccutil`.

* Fixed the macOS `find_cmd` table hanging or returning wrong paths for some file names.

* Fixed the `project_path` of Cursor desktop app sessions on Windows, which included the drive letter as an extra folder.

* Updated `macadmins/osquery-extension` to v1.5.6.

* Updated Orbit CA certs. This removed five root certificates that are no longer in Mozilla's list: Buypass Class 2 Root CA, Buypass Class 3 Root CA, QuoVadis Root CA 1 G3, QuoVadis Root CA 3 G3, and Certigna Root CA.

* Updated `github.com/gorilla/websocket` and `golang.org/x/crypto` to fix vulnerabilities GO-2026-6278 and GO-2026-5932.

* Updated Go to 1.27.5.

## 1.65.0 (Dec 10, 2026)

* **Breaking change:** Renamed fleetd's `sshd_config` table (added in fleetd 1.64.0) to `fleetd_sshd_config` on macOS and Linux. This breaking change ships outside a major version because osquery 5.25.0 adds its own built-in `sshd_config` table, which replaces fleetd's table on hosts running osquery 5.25.0 or later, whether or not fleetd renames its table. osquery's `sshd_config` has different columns (`keyword`, `argument`, `match`, `path`), requires a `path` constraint, and doesn't report settings left at their defaults. Reports, policies, and automations that query `sshd_config` for fleetd's columns (`value` or `connection_spec`) will fail. Reports and policies that only use `keyword` can return different results. Update them to query `fleetd_sshd_config` instead.

* **Breaking change:** Changed fleetd to rename its Windows Installed apps entry from "Fleet osquery" to "Fleet", and its Linux process from `orbit` to `fleet`, once the Fleet server is on Fleet 5. Service names, the launchd label, the systemd unit, package names, install paths and the installer name don't change. Update policies, scripts and monitoring that look for the name "Fleet osquery" on Windows or the process name `orbit` on Linux.

* Changed the name Windows Task Manager shows for fleetd from "Orbit osquery runtime and autoupdater" to "Fleet", with any Fleet server version. App Control for Business (WDAC) rules that match orbit.exe by file description need the new name; the product name stays "Fleet osquery".

* Added the `apple_accounts` table on macOS, which reports the Apple Account each local user is signed in to by reading `~/Library/Accounts/Accounts4.sqlite`. On macOS 27, `~/Library/Preferences/MobileMeAccounts.plist` no longer lists the account. Requires Full Disk Access for fleetd. Its `is_primary` and `is_managed` columns show which Apple Account is signed in to System Settings and whether it is a Managed Apple Account, so a policy can allow personal Apple Accounts added in Internet Accounts while requiring a Managed Apple Account as the primary one.

* Added Granola and Grok Bot to the fleetd `ai_tools` table. Grok Bot is reported separately from the Grok CLI.

* Updated fleetd to restart when osquery drops its extension, which brings back fleetd-provided tables (e.g. `go_binaries`, `file_lines`, `ai_tools`). Before, those tables could stay unavailable for hours until fleetd restarted.

* Changed host identity certificate renewals to be signed over the new key.

* Improved credential handling in Fleet Desktop launch.

* Removed the "Fleet Desktop" tooltip from the Fleet Desktop menu bar icon on macOS to avoid a macOS 27.2+ bug that leaves the tooltip stuck on screen.

* Fixed fleetd re-enrolling over and over when it couldn't save its node key (for example, after its install directory was removed while it was running). Each re-enroll created a new `fleet_enrolled` activity and webhook delivery. fleetd now exits instead of enrolling when its install directory is gone, and retries only the save when the save fails after enrolling.

* Fixed fleetd on Linux and Windows calling the setup experience status endpoint after enrolling when setup experience isn't enabled. On Fleet Free, each call failed with a `missing or invalid license` error, on every config poll until fleetd restarted.

* Fixed fleetd failing to open the end user authentication page on Linux X11 sessions whose display manager stores the X authority file at a per-login path (e.g. SDDM on openSUSE), by passing the user's `XAUTHORITY` to the browser.

* Fixed the `mdm_bridge` table failing with `0x80070032` on some Windows hosts, such as Dell Pro Micro Plus models, so policies that use it had no result. fleetd now writes the EmbeddedMode `Flags` value that Windows expects on hosts whose SMBIOS table layout makes Windows miss the system UUID.

* Fixed the `mdm_bridge` table failing with `0x8007139F` on Windows hosts where local MDM management wasn't registered yet.

* Fixed the macOS `app_icons` table failing for every app on macOS versions that render app icons with 16-bit floating-point samples.

* Updated Go to 1.27.4.

* Updated Orbit CA certs.

## 1.64.0 (Nov 18, 2026)

* Added the `ai_agent_sessions` and `ai_agent_session_messages` tables to fleetd. They report the sessions of AI coding agents (Claude Code, Copilot CLI, Cursor CLI, Codex CLI, and Gemini CLI) in every user's home directory, including the account or authentication method each agent uses and each tool call's action, target, and outcome. Each tool call has a `tool_call_index` within its session, so a long session's tool calls can be read in pages.

* Added the `amcache_application_files`, `amcache_applications`, `amcache_application_shortcuts`, `amcache_driver_binaries`, `amcache_driver_packages`, `amcache_device_pnp`, and `amcache_device_containers` tables to fleetd on Windows. They read the Windows Amcache hive for incident response investigations.

* Added the `sshd_config` table on macOS and Linux to report the OpenSSH server's effective configuration (`sshd -G`), including `Match` block evaluation for a given connection.

* On Windows, added reporting of the device's Autopilot device ID at enrollment, so Fleet can match the device to its pending Autopilot host without relying on the hardware serial.

* Added support for osquery config notifications over the WebSocket transport. When Fleet enables this, fleetd fetches osquery's config from Fleet as soon as Fleet notifies it of a change, and at the interval Fleet sets (10 minutes by default) instead of every minute. Hosts whose `command_line_flags` set `config_plugin` to a plugin other than `tls` keep using that plugin.

* fleetd no longer installs or launches its built-in Nudge for macOS 13 and older. Nudge is still available as a Fleet-maintained app.

* Hardened how fleetd reports the Entra device ID on macOS for Fleet's Microsoft Entra conditional access integration.

* fleetd no longer crash-loops when another osquery extension already registered a table with the same name as one of fleetd's tables. fleetd now skips its conflicting table, logs a warning, and keeps running.

* Set `XDG_RUNTIME_DIR` when running dialogs and Fleet Desktop as the logged-in user, so the LUKS passphrase prompt opens on Wayland compositors whose socket isn't `wayland-0` (e.g. Hyprland on Omarchy).

* Fixed the Linux setup experience opening Firefox instead of the user's default browser; `xdg-open` is now preferred and Firefox is only used when `xdg-open` is unavailable.

* Fixed the `bitlocker_key_protectors` table returning an error instead of no rows on Windows hosts where BitLocker is not installed, such as Windows Server with the BitLocker feature turned off.

* Fixed memory leaks in the macOS `app_icons` table that grew orbit's memory use on each query, and a crash when an app's icon image could not be loaded.

## 1.63.0 (Oct 30, 2026)

* Added the following fixes and improvements for NixOS support:
  * Added `--osqueryd-path`, `--desktop-path` and `--osquery-log-path` flags to fleetd so systems that manage their own osquery (e.g. NixOS) can run fleetd with `--disable-updates` and no components downloaded from the update server.
  * Added the `fleetd_nix_packages` table to report packages installed in the NixOS system profile and users' Nix and Home Manager profiles, including their runtime dependencies.
  * Fixed script execution on NixOS, which has no `/bin/bash`, by resolving a missing shebang interpreter from the system profile (`/run/current-system/sw/bin`).
  * Fixed the setup experience browser launch on Linux hosts without `/usr/bin/xdg-open` by resolving `xdg-open`/`firefox` through the user's login shell.
  * Fixed Fleet Desktop never starting on NixOS by resolving `sudo` at `/run/wrappers/bin/sudo`, which is not on the PATH systemd gives services there, and made a failed Fleet Desktop launch visible at the default log level.
  * Fixed the `cryptsetup_status`, `nftables`, `lsblk`, and `dconf_read` tables on NixOS, where the binaries they run are not in `/usr/bin` or `/usr/sbin`.

* Improved orbit config fetching when connected over the WebSocket transport: fleetd now fetches its config as soon as Fleet notifies it of a change (for example, a script or software install was queued), and polls at the interval Fleet sets (5 minutes by default) instead of every 30 seconds while it has nothing pending.

* Added support on Windows for an enroll secret delivered by Fleet MDM through the registry. When fleetd has to re-enroll and its stored secret is rejected, it picks up a secret a Fleet admin resent through the profile that carries it, without a restart.

* Added `label`, `title`, `version`, `size_kib`, `recommended`, and `action` columns to the `software_update` table on macOS, so each available Apple software update is reported as its own row. The existing `software_update_required` column is unchanged. Queries that arrive while a scan is running now share it, and successful results are reused for up to 5 minutes.

* Fleet Desktop's tray icon and "My device" issue count now ignore policies that admins hid from end users.

* Updated fleetd's host identity certificate enrollment to share the Fleet server's SCEP client. It now accepts a CA certificate chain served as PKCS7 and reports a malformed SCEP reply as an error instead of crashing.

* Fleet Desktop for macOS is now built on macOS 15, matching the minimum macOS version supported by Fleet. Fleet Desktop no longer runs on macOS 14.

* Fixed hosts not answering refetches and live reports for up to 10 minutes after waking from sleep or changing networks (e.g. Wi-Fi or VPN) when the WebSocket transport is enabled. Orbit now pings the server to detect a dead connection within about 45 seconds and falls back to polling.

* Fixed refetches, live reports, and config checks stalling for up to ~15 minutes after a network change (e.g. a VPN reconnect) silently dropped fleetd's connection to Fleet.

* Removed the exponential backoff from orbit's config polling. It was entered on any error, including errors that didn't come from the Fleet server (such as a failed software install, or a "missing or invalid license" error on Fleet Free right after enrollment), delaying later software installs and scripts by up to 5 minutes. On errors, orbit now retries at its normal polling interval.

* Fixed the `homebrew_outdated` table timing out or failing on Macs where Homebrew's auto-update is slow: the table no longer runs Homebrew's auto-update, and only refreshes Homebrew's package data, at most once a day. Errors now include Homebrew's own error message instead of only "exit status 1". Results are cached for 5 minutes so policies that each query the table share one Homebrew run.

* Fixed the `nvram_info` table reporting AMFI as enabled when `boot-args` disables it with a hex or other non-1 value (e.g. `amfi_get_out_of_my_way=0x1`), which caused the macOS CIS 5.1.3 policy to pass incorrectly.

## 1.62.1 (Oct 22, 2026)

* Security fix: this release stops fleetd from trusting the certificates affected by the eMudhra intermediate CA key compromise. We recommend updating all hosts.
  * Orbit now updates the `certs.pem` CA bundle that osquery uses to connect to Fleet to the version embedded in orbit. Previously, hosts kept the bundle from the `fleetctl` version that built their package. Hosts that use `--fleet-certificate` are not affected.
  * Removed the emSign ECC Root CA - G3, emSign Root CA - C1, and emSign ECC Root CA - C3 root certificates from the CA bundle embedded in Orbit, matching curl's CA bundle, following the eMudhra intermediate CA key compromise.
  * Updated Go to 1.27.3.

## 1.62.0 (Oct 19, 2026)

* Fixed an Orbit crash loop on hosts that were deleted from Fleet while offline: a failed device token rotation at startup is now logged instead of exiting, so Orbit can re-enroll.

* Updated Go to 1.27.1.

* Added the following fixes and improvements to the BitLocker functionality:
  * Added support for Windows end users without local admin rights to create the BitLocker startup PIN their fleet requires. fleetd applies the PIN submitted on the My device page, replaces the volume's TPM-only protector with a TPM and PIN protector, and reports the result to Fleet. Fleet Desktop shows a Windows notification with a Create PIN button when a PIN is needed.
  * Fixed fleetd silently removing the BitLocker startup PIN or USB startup key requirement from a Windows host when it rotated the host's recovery key. Rotation added a TPM-only protector even when the volume already had a TPM and PIN protector, or an external startup key, and the added protector unlocked the volume at startup without the PIN or the USB key. Fleetd now adds a TPM protector only when the volume has no protector that can already unlock it at startup.
  * Fixed fleetd ignoring a paused BitLocker encryption or decryption on a Windows host. Fleetd now resumes a paused encryption, and reports a paused decryption to Fleet so the reason appears in the host's disk encryption details.
  * Fixed fleetd ignoring a Windows volume whose BitLocker startup protectors had been deleted while protection stayed on. Fleetd now adds a protector that can unlock the disk at startup.
  * Fixed a Windows host taking up to an hour to report its disk encryption as verified after Fleet escrowed its BitLocker recovery key, which most often affected hosts migrating from another MDM. fleetd waited an hour after each successful encryption, key rotation, or escrow before it would act again, so a host whose state changed shortly afterwards sat at "Enforcing" until the wait elapsed or the host restarted. The wait is now five minutes, and fleetd logs when it is waiting.

* Extended the `executable_hashes` table to hash Mach-O executable files, not only app bundles. A new `path_type` column reports `bundle` or `file`, a new `hash_state` column reports `hashed`, `deferred` or `unavailable`, `executable_path` resolves symlinks for files, and files that are not Mach-O executables return no row. Hashes are cached per file on inode, size and change time, symlinks and hard links to one file are hashed once, the bytes hashed per run are capped (queries within ten minutes share one cap) so a large tree is hashed over several runs while app bundles are always hashed, a file the cap deferred still returns a row with `hash_state` `deferred` and an empty hash so the rows for a path are the complete set of Mach-O files it holds, and an unreadable file no longer fails the whole query: a Mach-O file that cannot be read returns no row, and an app bundle whose executable cannot be read still returns its row with an empty hash.

* Fixed orbit on Windows not switching back to a previously downloaded version when the `orbit` update channel was changed back to it (e.g. `stable` -> `1.52.1` -> `stable`). The symlink is now updated even when the binary for the channel is already cached locally.

* Fixed fleetd crashing on Windows ARM64 hosts when the `windows_updates` or `windows_update_history` tables were queried. The go-ole dependency converted OLE dates with a syscall whose ARM64 calling convention was wrong, so any pending update with a date caused an access violation that killed orbit and osqueryd. Dates are now converted in pure Go.

* Fixed the `santa_status` table to run the binary inside `/Applications/Santa.app`.

* Added a `sentinelone` table to fleetd, reporting the local SentinelOne agent's version, operational state, protection status, daemon health, and management console connection from `sentinelctl status` on macOS, Windows, and Linux. Hosts without SentinelOne installed return no rows.

* Added the `apfs_crypto_users` table (macOS) to report APFS cryptographic users, including Secure Token / volume-owner status, so admins can find hosts where no local user owns the volume.

* Updated github.com/apache/thrift from 0.23.0 to 0.24.0.

* Added a `netskope` table to fleetd, reporting the local Netskope client's version, client and tunnel status, steering configuration, and tenant from `nsdiag -f` on macOS, Windows, and Linux. The table always returns one row: hosts without the client report `client_installed` as 0, and hosts where the client is installed but its state could not be read report why in the `error` column.

* Fixed Orbit to always save a downloaded software installer using only the base name of the server-supplied filename.

* Added the following fixes and improvements to the `ai_tools` table:
  * Reduced the cost of the `ai_tools` table so it can run hourly on every host: network connections are enumerated only when a socket or a process-derived MCP server needs them (no `lsof` on macOS for inventory queries), per-process fields are read on first use, and agent binary hashes are cached while the binary is unchanged.
  * Changed the table to walk each user's home once for MCP configs, instruction files, frameworks and workspaces, reading each directory's listing instead of probing files one by one.
  * Changed the per-value calls osquery makes for an `ai_tools` query with a `type IN (...)` list to share one home enumeration, process snapshot and walk.
  * Updated agent rows to report the version of Claude Code and Cursor Agent installed by their native installers, and to report the installed binary instead of the bin-directory link in `path` (the link stays in `detail.binary_path`).
  * Fixed the table reporting Claude Code's `~/.claude` folder as a second `claude-code` agent once it contained skills.
  * Fixed framework detection missing Python dependencies written with a version specifier, extras or environment marker, and added `requirements.txt` as a source.
  * Fixed the table reporting project instruction files, MCP configs and agent candidates twice on case-insensitive filesystems (once under `~/Projects` and once under `~/projects`).

* Changed Fleet Desktop for Linux (amd64) to build as a pure Go static binary (`CGO_ENABLED=0`) instead of a musl/cgo build inside a Docker image. The arm64 build was already pure Go, so it is unchanged. The binary still has no libc dependency and runs on Ubuntu 20.04 and newer; the only runtime difference is that name resolution uses Go's built-in resolver rather than musl's.

* Updated fleetd to tell Fleet servers that support it when the Linux disk encryption passphrase prompt is dismissed or times out, so the end user can select "Create key" again right away instead of waiting out the retry window. Also updated fleetd to keep the request marked as in progress through passphrase retries and key creation, and to report failures that happen before the prompt (missing cryptsetup, no dialog tool, root disk not found) so they show up in Fleet instead of leaving the request hanging.

## 1.61.0 (Sep 14, 2026)

* Added support for the Fleet server's experimental WebSocket notification transport (ADR-0011). When the server enables it, fleetd keeps a WebSocket connection open to the server, registers itself as osquery's distributed plugin, and runs a distributed read as soon as the server sends a notification, instead of osquery polling for distributed queries every 10 seconds. fleetd falls back to polling while the connection is down.

* Added a 30-second timeout to fleetd's requests to the Fleet server, so a request that hangs is retried instead of stalling fleetd indefinitely.

* Added a 60-second stall timeout to software installer downloads, so a download that stops receiving data is retried instead of hanging indefinitely. Slow but progressing downloads are not affected.

* Added support for restoring BitLocker protection on Windows hosts whose volume is already encrypted but has protection turned off. If the volume has no TPM protector, fleetd adds one before turning protection back on. fleetd waits while a restart is pending, and reports the reason to Fleet when it can't restore protection.

* Updated `macadmins/osquery-extension` to `v1.5.4`, which includes the following changes:

* Fixed the `munki_info` table failing on hosts where Munki reported items it couldn't install, which left those hosts without Munki version, error, and warning data.

* Added the `touchid_system_config` and `touchid_user_config` tables for macOS.

* Added the `privileges_events` table for macOS, which reports admin privilege changes and tamper attempts recorded by SAP Privileges.

* Fixed the `macadmins_unified_log` table returning an extra empty row at the end of every result.

* Fixed and improved the `santa_allowed` and `santa_denied` tables:

* Fixed the tables returning no results on hosts where Santa is running, most often in monitor mode. A single log line longer than 64KB (Santa logs process arguments, which have no practical size limit), a log rotation during a read, or an archive that couldn't be decompressed caused every event read from the other Santa log files to be discarded. Reads are now best effort: over-long lines are truncated, a file that can't be read no longer discards the events read from the other files, and failures are logged instead of silently returning zero rows.

* Fixed fleetd skipping rotated Santa logs that haven't been compressed, so the tables no longer miss events on hosts whose newsyslog configuration leaves archives uncompressed.

* Improved performance: the tables now parse Santa logs about 3x faster while allocating 5-7x less memory, and stop reading rotated logs once they have the most recent 10,000 events, so on a busy host the compressed archives are no longer decompressed on every query.

* Fixed Linux disk encryption key escrow rejecting a valid passphrase with "Passphrase incorrect" on hosts whose shell startup files print to stdout. fleetd read the passphrase from the dialog's stdout, which is also where the login shell's startup files write, so their output was captured as part of the passphrase. fleetd now delimits the dialog's own output so the passphrase can be read back separately.

* Fixed fleetd attempting BitLocker encryption on an already-encrypted volume when the volume's status couldn't be read. This deleted the volume's key protectors and could leave the host requiring its recovery key at the next restart.

* Fixed fleetd package installs silently overwriting a user-provided `osquery.flags` with an empty file when the package was built without `--osquery-flagfile`.

* Fixed Windows hosts installed from a network path failing to uninstall or reinstall fleetd when the original install source was no longer available.

## 1.60.0 (Sep 03, 2026)

* Added Windows support for the Fleet-managed local admin account: when the setting is enabled for the host's fleet, fleetd creates the hidden `_fleetadmin` administrator account, keeps it off the sign-in screen, and escrows its password to Fleet.

* Added the `homebrew_outdated` table to fleetd for querying outdated Homebrew packages (formulae and casks) on macOS, exposing installed and latest-available versions.

- * Fixed Migrate MDM webhook showing an error on macOS by checking local MDM enrollment status before firing.

* Added a `--bypass-end-user-auth` flag (env `ORBIT_BYPASS_END_USER_AUTH`) that skips the end-user authentication prompt during enrollment on Linux and Windows by not advertising the end-user auth capability to the Fleet server. When a Windows MDM EUA token is present, it takes precedence and end-user auth is still processed.

* Added new `apple_hardware_info` osquery extension table (macOS only) with a `marketing_name` column that returns the human-readable marketing name for the current Apple device.

* Fixed `.py` package install scripts being written to the host with a `.sh` extension, which produced misleading Python tracebacks.

* Added the underlying execution error to an install script's output when the script can't be run at all (exit code -1), so the failure names the interpreter that couldn't be resolved instead of reporting nothing.

* Updated client response type for the `GET /api/latest/fleet/device/{token}/policies` endpoint for consistency with the server response type (`fleet.DevicePolicy`).

* Updated Go to 1.26.7.

* Updated Orbit CA certs.

## 1.59.0 (Aug 13, 2026)

* Added a new `ai_tools` table that inventories AI software (desktop apps, IDE plugins, agent CLIs, MCP servers, live AI/MCP sockets, agent instruction files, and browser extensions) with a `type` discriminator and per-row `risk_flags`, `sha256`, and JSON `detail` columns.

* Fixed LUKS disk encryption key escrow failing with a misleading "passphrase incorrect" error on Linux hosts whose passphrase is stored in a key slot other than slot 0. The existing passphrase is now validated against any key slot.

* Removed the wmic.exe dependency in the `mdm_bridge` table implementation.

* Upgraded the nfpm packaging dependency in `fleetctl` to v2.47.0.

* Updated Orbit CA certs.

## 1.58.0 (Jul 17, 2026)

* Fixed Orbit and Fleet Desktop stripping the subpath from `--fleet-url`, which caused 404s on all API calls when Fleet is deployed at a subpath (e.g. `https://host/subpath`).

* Fixed orbit repeatedly reading `/proc/stat` (and `/proc/uptime` on containerized hosts) once per running process every time it enumerated the process table (for example, the Fleet Desktop watchdog that polls every 15s). Orbit now caches the system boot time, eliminating the redundant reads.

* Fixed a bug where fleetd could not start on-demand Windows MDM sessions on some Windows hosts, leaving queued Windows MDM commands pending for up to 8 hours. fleetd now recognizes the Fleet enrollment by any enrolled (non-zero) `EnrollmentState`.

* Added support for escrowing snapd-managed TPM-backed FDE recovery keys (Ubuntu 26+). Orbit now detects snapd-managed LUKS2 volumes from token metadata and enrolls a dedicated `fleet-escrow` recovery key via the snapd `/v2/system-volumes` socket, escrowing silently without any end-user dialog.

* Updated Go to 1.26.5.

* Added exponential backoff with jitter to orbit's config polling loop. On server errors (5xx, network failures), orbit now doubles its retry interval (capped at 5 minutes) instead of retrying at a fixed 30s rate. A single success resets to the normal 30s interval.

## 1.57.0 (Jun 29, 2026)

* Bumped github.com/containerd/containerd from 1.7.32 to 1.7.33.

* Added exponential backoff with jitter to Fleet Desktop's server polling. On error (401, 5xx, network failure), Desktop now doubles its retry interval (capped at 30 minutes) instead of retrying at a fixed rate. A single success resets to the normal interval. This prevents request storms that can overwhelm the database when many hosts have expired tokens.

* Added support for on-demand Windows MDM sync. When the Fleet server requests it, fleetd now starts an OMA-DM management session so queued Windows MDM commands are delivered promptly even when the device's MDM poll schedule has been relaxed. This lets the server reduce the Windows MDM poll frequency without increasing command latency.

* Added `daemon_reachable` and `error` columns to the `santa_status` fleetd table so the table reports a row (with the santactl error) when the Santa daemon is unreachable instead of silently returning zero rows.

* Fixed confusing keychain error logs (`secret cannot be empty` and `failed to retrieve enroll secret from default keychain: %!w(<nil>)`) emitted by fleetd during ABM enrollment of packages built with `--use-system-configuration`. Such packages no longer ship an empty `/opt/orbit/secret.txt`.

* Updated Go to 1.26.4.

* Fixed fleetd leaving thousands of zombie `sudo` processes on Linux when Fleet Desktop repeatedly failed to start.

* Added INFO-level orbit logging that records why a host (re-)enrolls: when the node key file is missing or empty, when the server rejects the node key with a 401 (including the request path), and which server is being enrolled against.

* Hardened orbit against unexpected re-enrollments: a transient or spurious 401 no longer immediately discards a valid node key. Orbit now waits until 401s have persisted for a grace period before re-enrolling, and writes the new node key atomically so an existing key is never deleted or truncated until a replacement has been obtained.

* Fixed a macOS detail query error caused by app bundles (such as Apple's `XProtect`) that declare an executable in their `Info.plist` but ship no binary at that path; the executable SHA256 is now left empty instead of failing the query.

* Adds an optional, queryable `socket_path` column to both `containerd_containers` and `containerd_mounts` (defaults to /run/containerd/containerd.sock when no value is specified, maintaining backwards compatibility).

* Fixed an issue where a corrupt osqueryd or Fleet Desktop binary (e.g. from a truncated update download) would cause orbit to crash-loop indefinitely. Orbit now detects an executable that fails to run, removes the corrupt component, and re-downloads it from the update server.

## 1.56.3 (Jun 11, 2026)

* Fixed fleetd clearing pre-packaged/user-provided osquery flagfiles (`osquery.flags`) when `command_line_flags` is unset in the agent settings. Setting `command_line_flags` to an empty document (`{}` or `null`) still explicitly clears the flagfile.

## 1.56.2 (Jun 04, 2026)

* Added the `orbit.debug_logging_on_enroll_duration` agent option to allow enabling orbit debug logging for a specified time period after enrollment.

* Fixed Fleet Desktop failing to start on openSUSE Leap 16, by dropping the `-i` (login shell) flag from the sudo invocation used to launch Fleet Desktop and key-escrow dialogs as the logged-in user.

* Updated orbit to rotate desktop token ("identifier" file) even if Fleet Desktop is disabled.

* Improved validation around file paths in Orbit.

* Fixed Fleet Desktop tray icon in KDE:
  * Fixed the tray icon appearing oversized in KDE Plasma on Linux installs when hosts have kde-plasma-desktop installed alongside another window manager.
  * Used the color version of the icon on KDE to improve UX on light/dark themes.

* Updated Go to 1.26.3.

* Added new `adobe_plugins` osquery extension table to fleetd that detects Adobe CEP, UXP, and native plug-ins on macOS and Windows by scanning well-known directories and parsing plugin manifests for name, version, vendor, host application, and other metadata.

## 1.55.0 (May 05, 2026)

* Updated Go to 1.26.2.

* Changed orbit to rotate the BitLocker recovery key (adding a new Fleet-managed protector and removing old ones) instead of decrypting and re-encrypting the entire disk when a Windows disk was already encrypted and Fleet needed the recovery key. This avoided the `FVE_E_AUTOUNLOCK_ENABLED` error loop on machines with secondary drives using auto-unlock.

* Bumped https://github.com/macadmins/osquery-extension to v1.4.1.

* Added `network_quality` table from https://github.com/macadmins/osquery-extension to macOS.

* Removed debugging symbols from orbit and Fleet Desktop executables (to reduce binary size).

* Updated orbit to pass EUA token during enrollment request.

* Fixed Windows Autopilot SSO prompt not recoverable if closed by periodically re-opening the SSO browser window every 5 minutes until authentication is completed.

## 1.54.0 (Apr 07, 2026)

* Fixed orbit crash loop when `updates-metadata.json` has incorrect file permissions by self-healing via `chmod` instead of fatally erroring.

* Improved initial loading state of macOS setup experience when displaying web view UI.

* Fixed an issue where the automatic migration preview would show when the device was not MDM-enrolled and not enrolled via DEP.

* Fixed a case where `app_sso_platform` does not return any data if Platform SSO is configured but the user has not yet completed registration.

* Added `registration_completed` and `login_type` columns to `app_sso_platform` table.

* Updated script validation to support python interpreters on macOS and Linux.

* Added a new `disk_space` fleetd table for macOS that reports accurate available disk space including purgeable storage.

* Added `macos_thermal_pressure`, `macos_soc_power`, `macadmins_wifi_network`, and `local_network_permissions` tables from https://github.com/macadmins/osquery-extension.

* Fixed BitLocker encryption failing with `E_INVALIDARG` after migrating Windows devices from another MDM. Fleet now reads the `OSEncryptionType` registry policy to use the correct encryption mode and cleans up stale key protectors from previous failed attempts.

* Fixed a bug where the fleetd `executable_hashes` table failed to compute hashes for app bundles with emoji characters in their names.

* Updated Go to 1.26.1.

* Added `go_binaries` table to detect Go binaries installed via `go install` in user directories.

## 1.53.1 (Mar 18, 2026)

* Updated github.com/shirou/gopsutil from v3 to v4 to fix a crash in Apple M5 hardware.

## 1.53.0 (Mar 03, 2026)

* Improved GUI user detection in orbit to use the correct active GUI session when starting Fleet Desktop.

* Fixed a COM deadlock on Windows that could cause orbit to become unresponsive during BitLocker encryption enforcement. BitLocker operations now run on a dedicated COM thread instead of sharing the global comshim singleton with other subsystems.

* Fixed the "app_sso_platform" table to return empty result set if Kerberos status is not available.

* Fixed icon size on KDE environments.

* Fixed old escrow method on macOS to use environment variables on the TCL script.

* Improved detection of `DISPLAY` variable in X11 sessions.

* Added a system tray title to Fleet Desktop to make sure that the system tray ID is static, not dynamic.

## 1.52.1 (Feb 20, 2026)

* Fixed panic in `orbit` when auto-updates are disabled.

## 1.52.0 (Feb 16, 2026)

* Updated `macadmins/osquery-extensions` to v1.3.2.

* Updated `Migrate to Fleet` webhook to always send when device is seen as unmanaged.

* Harden `app_sso_platform` table command execution to prevent command injection.

* Added 'AlternativeBrowserHost' to Desktop Summary payload and updated Fleet Desktop to use it over the alternative browser host set via the env.

* Updated fleetd to ignore the `gdm-greeter` user in GNOME 49 sessions when starting Fleet Desktop.

* Added `musl-tools` to fleet-desktop build process to fix GLIBC incompatibility that caused orbit agent to fail when updating fleet-desktop on Ubuntu 20.04.

* Added `containerd_mounts` table on Linux to query container mount information from containerd.

* Added dummy implementation of `orbit_info` table to the orbit shell.

* Set `--tls_accept_gzip=true` when connecting osquery to Fleet. This should have no effect until gzip is also enabled on the Fleet server (a new Fleet server configuration `FLEET_SERVER_GZIP_RESPONSES=true` is coming in v4.81.0).

## 1.51.1 (Jan 28, 2026)

* Improved "Fleet Desktop" description in Windows' system tray.

* Updated Orbit CA certs.

* Switched Fleet logo in macOS Desktop from a PNG to an SVG.

* Fixed bugs in auto-update of `.tar.gz` components ("Fleet Desktop" and osqueryd) in orbit.

* Updated Go to 1.25.5.

* Fixed macOS `fleet-desktop` that was being displayed as dirty by `go version -m`.

* Updated github.com/shoenig/go-m1cpu to v0.1.7 to fix a build warning on Apple silicon.

* Implemented the `executable_hashes` `fleetd` table, providing easy access to the SHA-256 hash and absolute path of the main executable for macOS app bundles matching the `path` in the query’s WHERE clause. Supports exact matches or multiple bundles via LIKE.

## 1.50.2 (Dec 12, 2025)

* Fixed an issue where macOS devices would fail to enroll when end-user authentication was configured.

## 1.50.1 (Nov 27, 2025)

* Upgraded macadmins osquery-extension to v1.2.7.

* Exposed `crowdstrike_falcon` osquery table from macadmins extension.

* Added support for requiring end-user authentication before enrolling Windows and Linux devices.

* Added `yaml_to_json` table for converting YAML in input to JSON in output.  

* Added `file_contents` table for retrieving contents of a file. This table is like `file_lines` but returns the full file contents in a single row rather than a separate row for each line.

* Fixed handling of various parsing bugs that caused the falconctl_options table to fail to load in some circumsatances.

## 1.49.1 (Oct 27, 2025)

* Added `mcp_listening_servers` table to find MCP servers listening over HTTP.

* Added `santa_status`, `santa_allowed`, and `santa_denied` tables for Santa support.

* Added windows support for web setup experience.

* Setup experience for macOS hosts may now be configured to halt if any software install fails (requires Fleet server 4.76.0)

* Added Contact IT button when MDM migration fails and Organization support URL is set up on Fleet server.

* Improved orbit debug logs when HTTP response contains a large HTML page.

## 1.48.1 (Sep 24, 2025)

* During setup experience, try software installs up to 3 times by default in case of intermittent failures.

* Added agent support for setup experience on Linux

* Add `fleetd_pacman_packages` table for `pacman` package manager

* Fixed desktop app launch on some Linux systems by reverting to using sudo.

* Fixed Fleet Desktop failing to launch the browser, or launching the wrong browser, in Wayland sessions and/or when the browser is installed as a Flatpak or Snap.

* Added logic to detect OpenSUSE to address emoji rendering issues in Fleet Desktop system tray menu

* Fixed duplicate enrolled macOS UUIDs/SNs: for macOS, orbit saves hardware UUID to a file and forces a re-enrollment if the hardware UUID has changed. Existing duplicate hosts on the server are unaffected by this agent change.

* Fixed issue with `orbit shell` ignoring disable updates flag.

* Since new macOS/Linux packages built with `fleetctl 4.75.0` or higher do not have embedded osqueryd.app.tar.gz and desktop.tar.gz, orbit can now use osqueryd.app.tar.gz.sha512 and desktop.tar.gz.sha512/desktop.app.tar.gz.sha512 hash caches to check if an update is needed.

* Updated Go to 1.25.1.

* Updated httpsig-go library to 1.2.0 (for host identity certificates and HTTP message signatures).

## 1.47.4 (Sep 11, 2025)

* Updated Swift Dialog in Fleet's TUF repo to 2.5.6 and modified Migration dialog layout to display properly with 2.5.6.

## 1.47.3 (Sep 10, 2025)

* Fixed a crash loop on Fleet Free when Fleet Desktop is enabled.

## 1.47.2 (Sep 04, 2025)

* Fixed bug where "Self-service" was still shown in Fleet Desktop menu when the host was offline.

* Added automatic host identity certificate renewal for TPM-backed certificates. When a certificate is within 180 days of expiration, orbit will automatically renew it using proof-of-possession with the existing certificate's private key.

* Updated Go to 1.24.6.

* Fixed issues with attestations: https://github.com/fleetdm/fleet/attestations

## 1.46.0 (Aug 15, 2025)

* Added support for fleetd TUF extensions on Linux arm64 and Windows arm64 devices.

* Fixed Fleet Desktop offline indicator to be less sensitive to transient network failures and faster recovery when connectivity is restored.

* Fixed bug on Fleet Desktop, 'About Fleet' menu item was not showing after the host is back online.

* Switched to `runuser` and `runcon` to launch fleet desktop with the correct SELinux context and user.

* Added support to generate a TPM 2.0 private key and issue a SCEP certificate for signing of HTTP requests (via new environment variable `ORBIT_FLEET_MANAGED_HOST_IDENTITY_CERTIFICATE`).

* Added new Orbit config flag, set if Disk Encryption is enforced enabled and the require BitLocker PIN flag is set.

* Added new fleetd table 'bitlocker_key_protectors' that returns what key protectors are setup on the system.

* Fixed an issue where Fleet Desktop would stop showing "Migrate to Fleet" for several minutes every hour after a device token refresh.

* Fixed tarball extraction failures due to unknown TAR headers.

* Fixed tarball extraction failures on archives that don't include a parent directory header before files in that directory.

* Updated Go to 1.24.5.

* Fixed bug with `mdm_bridge` Orbit table that caused panics due to invalid COM initialization.

## 1.45.1 (Jul 14th, 2025)

* Added feature for showing an informational message on Fleet Desktop if the host cannot connect to Fleet.

* Added new flag `--fleet-certificate` to `sudo orbit shell` command (which sets osquery's `--tls_server_certs` flag).

* Fixed issue with macOS MDM migration where fleetd did not fallback to parsing the `ConfigurationURL` when `ConfigurationWebURL` was not set in the MDM enrollment profile.

* Added the `macos_user_profiles` osquery extension table on darwin.

* Fixed an issue where Orbit would attempt to launch Fleet Desktop on Linux systems without a logged-in GUI user.

## 1.44.0 (Jun 26, 2025)

* Added `app_sso_platform` table to get Platform SSO extensions state information.

* Updated Go to 1.24.4.

## 1.43.0 (Jun 10, 2025)

* Fixed an issue where the setup experience window would never finish and close if a software installer was deleted while it was running.

* Add `containerd_containers` table on Linux.

* Revised "Migrate to Fleet" link anchor text.

* Added two new Linux tables:
  * `lsblk`: populated from the output of running `lsblk -n -O`.
  * `cryptsetup_luks_salt`: given a device path it returns all the key_slots and salts of said device.

* Added new column `cdhash_sha256` to `codesign` table.

## 1.42.0 (May 15, 2025)

* Made the macOS Setup Experience dialog more reliable by preventing system sleep while it is shown, changing the key combo to cmd+shift+x to exit, keeping it on top of all other windows and making sure it closes once it completes.

* Fixed "concurrent map writes" crashes in orbit when both `EscrowBuddy` and `swiftDialog` components are updated/fetched.

* Removed popup loading indicator for LUKS key escrow.

* Fixed an issue causing Nudge launch failures.

* Improved support for wide aspect ratio icons in the MDM setup experience and migration dialogs for
  Apple devices.

* When fleetd on a Windows host installs an update it detects from TUF, also update the corresponding `DisplayVersion` in the Registry.

* Added automatic extraction of .tar.gz/.tgz archives prior to running the associated install script.

* Updated Fleet Desktop's "My device" menu item to route to the policies tab on the "My device" web page.

* Updated Go to 1.24.2.

* Updated the `windows_updates` Orbit table so that results are only returned iff there are non-installed windows updates.

* Updated orbit linux CI builders to build (musl) static executable. (The main reason for this move was the deprecation of Ubuntu 20.04 runners by Github.)

## 1.41.0 (Apr 14, 2025)

* Fixed osquery flag parsing when the argument contained `=`.

* Added `dconf_read` table to get configuration information from GNOME.

* Added more logging to installation of software packages.

* Updated fleetd to report software installer download errors back to Fleet.

* Changed the way macos opens the fleet desktop app to better ensure successful launch.

* Added support for Windows ARM64 platform in fleetd (`fleetctl package --arch=arm64 --type=msi`).

* Updated Go to 1.24.1.

* Added a timeout so the desktop app retries if not displayed after 1 minute.

## 1.40.1 (Mar 14, 2025)

* Fixed LUKS key escrow in non-English system locales.

* Added logic to ensure only one instance of Fleet Desktop is running at a time.

* Fixed an issue where restarting the desktop manager on Ubuntu would cause the Fleet Desktop tray icon to disappear and not return.

## 1.39.1 (Feb 12, 2025)

* Fixed a bug where fleetd could not install software from an old fleet server.

## 1.39.0 (Feb 07, 2025)

* Fixed a bug where the `SystemDrive` environment variable was not being passed to osqueryd.

* Removed rollback to connect to Fleet's old TUF server (added in case 1.38.0 had an emergency bug).

* Added bash interpreter support for script execution.

* Fixed a bug where fleetd was not properly cleaning up temporary directories during software installation.

* Added support to download software installers from signed CDN URLs.

* Added retry logic to orbit's call to `POST /orbit/software_install/result` to account for momentary network failures causing an install to appear failed (e.g. when installing network extensions as part of an EDR).

* Added support for Wayland display sessions. Thanks @pboushy for [this](https://github.com/fleetdm/fleet/issues/19043#issuecomment-2625719309) contribution to fixing this issue.

* Added more client-side logging for software installs, scripts, and MDM setup experience.

## 1.38.0 (Jan 24, 2025), 1.38.1 (Jan 27, 2025)

* Added changes to migrate to new TUF repository from https://tuf.fleetctl.com to https://updates.fleetdm.com.

## 1.37.0 (Dec 13, 2024)

* Added support for key escrow on Ubuntu 20.04.

* Added support for kdialog Linux key escrow prompts for compatibility with Kubuntu systems. Currently supported browser on Kubuntu for Fleet desktop is Chrome.

* Fixed issue where the Linux encryption progress window in zenity was not displaying properly.

* Added support to migrate the MDM provider of Windows devices to Fleet.

* Added `nftables` table to show configuration for Linux `nftables` network filters.

* Updated Go to 1.23.4.

## 1.36.0 (Nov 25, 2024)

* Upgraded macadmins osquery-extension to v1.2.3.

* Added `computer_name` and `hardware_model` for fleetd enrollment.

* Added serial number for fleetd enrollment for Windows hosts (already present for macOS and Linux).

* Added `codesign` table to provide the "Team identifier" of macOS applications.

* Fixed stale Fleet Desktop token UUID after a macOS host completes Migration Assistant.

* Added functionality to support linux disk encryption key escrow including end user prompts and LUKS key management

* Fixed issue with fleetd not able to connect to Fleet server after Fleet MDM profiles have been removed.

* Fixed cases where self-service menu item temporarily disappeared from Fleet Desktop menu when it should have stayed visible.

## 1.35.0 (Nov 01, 2024)

* Fixed orbit startup to not exit when "root.json", "snapshot.json", or "targets.json" TUF signatures have expired.

* Added a UI for the Fleet setup experience to show users the status of software installs and script executions during macOS Setup Assistant.

* Fixed Fleet Desktop to gracefully shutdown when receiving interrupt and terminate signals.

* Added capability for fleetd to report vital errors to Fleet server, such as when Fleet Desktop is unable to start.

## 1.34.0 (Oct 02, 2024)

* Added a timeout to all script executions during software installs to prevent having install requests stuck in pending state forever.

## 1.33.0 (Sep 20, 2024)

* Added support to run the configured uninstall script when installer's post-install script fails.

* Updated Go to 1.23.1.

## 1.32.0 (Aug 29, 2024)

* Bumped macadmins extension to use SOFA feed sofafeed.macadmins.io

* Fixed Fleet Desktop to refresh host status when the user clicks on "My Device" or "Self-service" dropdown option.

* Updated Go to 1.22.6.

* Added ability for MDM migrations if the host is manually enrolled to a 3rd party MDM.

* Fixed a formatting error when an unrecognized error happens during BitLocker encryption.

## 1.31.0 (Aug 19, 2024)

* Fixed an issue that would display a disk encryption modal with MDM configured and FileVault enabled if the user hadn't escrowed the key in the past.

## 1.30.0 (Aug 05, 2024)

* Use Escrow Buddy to rotate FileVault keys on macOS

## 1.29.0 (Jul 24, 2024)

* Fixed a startup bug by performing an early restart of orbit if an agent options setting has changed.
* Implemented a small refactor of orbit subsystems.

## 1.28.0 (Jul 18, 2024)

* Hid "Self-service" in Fleet Desktop and My device page if there is no self-service software available.

* Fixed a bug that caused log Orbit's osquery table log output to be inconsistent.

* Added support for new agent option `script_execution_timeout` to configure seconds until a script is killed due to timeout.

* Updated Go to 1.22.4.

* Fixed boot loop caused by Linux hosts with no hardware UUID.

* Added support for Linux ARM64.

* Fixed bug where UTC timezone could cause error in `fleetd_logs` table time parsing.

## 1.27.0 (Jun 21, 2024)

* Disabled `mdm_bridge` table on Windows Server.

* Fixes an issue related to hardware UUIDs being cached in osquery's database. When an orbit install
  is transferred from one machine to another (e.g. via MacOS Migration Assistant), the new machine
  now shows up in Fleet as a separate host from the old one.

* Added support for `--end-user-email` option when building fleetd Linux packages.

* Fixed bug where MDM migration fails when attempting to renew enrollment profiles on macOS Sonoma devices.


## 1.26.0 (Jun 11, 2024)

* Added `tcc_access` table to `fleetd` for macOS.

* Fixed fleetd agent to identify HTTP calls from the SOFA macOS tables.

* Fixed Orbit to ignore-and-log osquery errors when it gets valid host info from osquery at startup.

* Added `fleetd_logs` table

* Fixed scripts that were blocking execution of other scripts after timing out on Windows.

* Added the `Self-service` menu item to Fleet Desktop.

* Updated Go to 1.22.3.

## 1.25.0 (May 22, 2024)

* Added code to detect value of `DISPLAY` variable of user instead of defaulting to `:0` (to support Ubuntu 24.04 with Xorg).

* Close idle connections every 55 minutes to prevent load balancers (like AWS ELB) from forcefully terminating long lived connections.

* Add support for executing zsh scripts on macOS and Linux hosts

* Windows orbit.exe and fleet-desktop.exe are now signed.

* Added ability to install software when requested by the Fleet server. Note that this is disabled unless the package was built with the `--enable-scripts` flag.

## 1.24.0 (Apr 17, 2024)

* Fixed script execution exit codes on windows by casting to signed integers to match windows interpreter.

* In `orbit_info` table, added `desktop_version` and `scripts_enabled` fields.

## 1.23.0 (Apr 08, 2024)

* Add `parse_json`, `parse_jsonl`, `parse_xml`, and `parse_ini` tables.

* Add exponential backoff to orbit enroll retries.

## 1.22.0 (Feb 26, 2024)

* Reduce error logs when orbit cannot connect to Fleet.

* Allow configuring a custom osquery database directory (`ORBIT_OSQUERY_DB` environment variable or `--osquery-db` flag).

* Upgrade go version to 1.21.7.

## 1.21.0 (Jan 30, 2024)

* For macOS hosts, fleetd now stores and retrieves enroll secret from macOS keychain. This feature is enabled for non-MDM flow. The MDM profile flow will be supported in a future release.

* For Windows hosts, fleetd now stores and retrieves enroll secret from Windows Credential Manager.

* Orbit will now kill pre-existing osqueryd processes during startup.

* Updated Windows Powershell evocation to run scripts in MTA mode to provide access to MDM configuration.

* Updated Go to 1.21.6.

* Fixed bug on Windows where Fleet Desktop tray icon was not showing in the task bar.

* Fixed bug on Windows where Orbit was not bringing the Fleet Desktop process up (when it was detected as not running).

* Updated script running logic to stop running scripts if the script content can't be fetched from
Fleet, which will preserve the order in which the scripts are queued.

## 1.20.1 (Jan 23, 2024)

* Attempt to automatically decrypt the disk before performing a BitLocker encryption if it was previously encrypted and Fleet doesn't have the key.

* Fixed an issue that would cause `fleetd` to report the wrong error if BitLocker encryption fails.

* Fixed the maximum age of a pending script when notifying fleetd of a script to run so that it matches the duration used elsewhere in Fleet.

* Fixed issue on MacOS with starting Fleet Desktop for the first time. MacOS would return an error
  if a user is not logged in via the GUI.

* Improved the HTTP client used by `fleetctl` and `fleetd` to prevent errors for 204 responses.

* Fixed a log timestamp to print the right duration value when a fleet update has exceeded the maximum number of retries.

## 1.20.0 (Jan 10, 2024)

* Allow configuring TUF channels of `orbit`, `osqueryd` and `desktop` from Fleet agent settings.

* Extended the script execution timeout to 5 minutes

* Add `uptime` column to `orbit_info` table.

* Added functionality to fleetd for macOS hosts to check for custom end user email field in Fleet MDM enrollment profile.

## 1.19.0 (Dec 22, 2023)

* Add `--host-identifier` option to fleetd to allow enrolling with a random identifier instead of the default behavior that uses the hardware UUID. This allows supporting running fleetd on VMs that have the same UUID and/or serial number.

* At fleetd startup/upgrade, reduced the number of API calls to the server.
  * Removed call to fleet/orbit/device_token unless token needs to be updated.
  * Changed call to fleet/device/{token}/desktop with a less resource intensive call to fleet/device/{token}/ping
  * Removed call to fleet/orbit/ping

* Reducing the number of fleetd calls to fleet/orbit/config endpoint by caching the config for 3 seconds.

* When fleet desktop is disabled, do not do API calls to desktop endpoints.

* Fixing fleetd to NOT make unnecessary duplicate call to orbit/device_token endpoint.

* Added initial randomization to update checker to prevent all agents updating at once.

* Add backoff functionality to download `fleetd` updates. With this update, `fleetd` is going to retry 3 times and then wait 24 hours to try again.

* Updated Go to 1.21.5.

## 1.18.3 (Nov 16, 2023)

* Removed glibc dependencies for Fleet Desktop on linux

* Adding support to manage Bitlocker operations through Orbit notifications

* Orbit is now properly reporting Bitlocker encryption errors to Fleet server

* Add a conditional check in the %postun script to prevent file deletion during RPM upgrade. The check ensures that files and directories are only removed during a full uninstall ( equals 0), safeguarding necessary files from unintended deletion during an upgrade.

* Allow to configure the orbit `--log-file` flag via an environment variable `ORBIT_LOG_FILE`.

* Updated Go to 1.21.3.

## 1.17.0 (Sep 28, 2023)

* Updated the image and the overall layout of the migration dialog

* Added a mechanism to retry a Fleet Desktop token when the Fleet server response indicates it has expired or is invalid.

* Upgraded Go version to 1.21.1

## 1.16.0 (Sep 6, 2023)

* Updated the default TUF update roots with the newest metadata in the server. (#13381)

* Updated bundled-in CA certificates. (#13446)

* Removed a listener for the OS. Kill signal since golang can't capture it. (#12861)

* Allow clients to report errors back to the server during the MDM migration flow. (#13189)

* Use OrbitNodeKey for windows mdm enrollment authentication instead of HostUUID (#12847)

* Implemented script execution on the fleetd agent (disabled by default). (#9583)

* Improved the MDM migration dialogs:
  * Adjusted the copy and images. (#13158)
  * Made sure that all dialogs take over the screen. (#13512)
  * Ensure migration dialog doesn't open automatically if it was opened manually. (#13505)

* Fixed theme detection and icon coloring issues for Fleet Desktop on Windows. (#13457)

## 1.2.0 - 1.15.0 (Oct 4, 2022 - Aug 17, 2023)

* Fixed an issue preventing Nudge from reading the configuration file delivered by Fleet on some installations. This only affects you if Nudge was enabled and configured on a host using Orbit v1.8.0.

* Added `pmset` table extension to Fleet for CIS check 2.9.1.

* Fixed a bug in Fleet Desktop causing it to spam servers without licenses for policies.

* Added support to enhance the DEP migration flow in macOS for MDM.

* Added `firmware_eficheck_integrity_check` table for macOS CIS 5.9.

* Fixed an issue where Orbit service on Windows was not creating the `secret-orbit-node-key.txt` with a restricted ACL.

* Added periodical restart of the `softwareupdated` service to work around a macOS bug.

* Set `--database_path` in the shell `osqueryd` invocation to retrieve UUID and other fields.

* Updated MDM migration flow to include checking the output of `profiles show -type enrollment`.

* Ensured MDM migration modal is not shown if the host is already enrolled into Fleet.

* Embedded Augeas lenses into Orbit on Unix platforms.

* Added a new table to support the CIS audit process.

* Added `sudo_info` table to Orbit for CIS checks 5.4 and 5.5 on macOS.

* Fixed an issue affecting macOS devices with MDM enabled that prevented Orbit from restarting if Nudge was still open.

* Added support to query Windows MDM enrollment status and enforce MDM commands through the `mdm_bridge` virtual table.

* Dumped pprof data into a `profiles` directory in the Orbit root directory on Unix systems when receiving a SIGUSR1.

* Added `launchctl bootstrap` retries in Orbit `pkg` installer to fix MDM deployments.

* Allowed `fleetd` to get an enroll secret and Fleet URL configuration from a macOS configuration profile.

* Added version information and icons to Orbit and Fleet Desktop binaries.

* Implemented a table to hold `user_login_settings` options extension via Orbit.

* Removed automatic functionality to call `launchctl kickstart -k softwareupdated`.

* Fixed a panic in `fleetd` that might occur when concurrent requests are made to the server.

* Fixed an issue where Orbit lost communication with Fleet server when the certificate used for insecure mode was deleted.

* Added `dscl` table to Orbit for CIS check 5.6 on macOS.

* Fixed an issue that prevented Orbit shell from running when the `osqueryd` instance attempted to register the same named pipe name.

* Ensured Orbit now installs properly on Windows Server 2012 and 2016 with legacy Orbit or Osquery previously installed.

* Fixed an Orbit bug causing repeated restarts when Fleet agent options were configured with `command_line_flags: {}`.

* Fixed an update bug where the Orbit symlink was not present.

* Adjusted the dialog shown during MDM migration to close when the "contact IT" button is pressed.

* Added support for mTLS to `fleetd`.

* Added `authdb` table for macOS CIS check 5.7.

* Fixed a crash that occurred when updates were disabled under certain conditions.

* Implemented a table to hold `csrutil_info` extension via Orbit.

* Fixed a bug that set a wrong Fleet URL in Windows installers.

* Added `sntp_request` table implementation to query NTP servers.

* Stopped rendering errors as tooltips in Fleet Desktop. Errors are now found in the logs.

* Retrieved UUID by reading the SMBIOS interface when WMI call fails on Windows.

* Implemented autoupdate and deploy extensions via Orbit.

* Implemented a table to hold `nvram_info` and `pwd_policy` options extension via Orbit.

* Improved the logic to read enroll secrets from macOS configuration profiles.

* Implemented `icloud_private_relay` table to get iCloud Private Relay status.

* Ensured Orbit kills any pre-existing Fleet Desktop processes at startup.

* Added support for `fleetd` to renew the MDM enrollment profile on pending devices.

* Fixed an issue in Windows where the Fleet service was getting killed if the start took longer than 30 seconds.

* Updated `fleetctl` to generate installer flags that are compatible with MySQL 8 & S3.

* Ensured Fleet Desktop app on Windows removes the tray icon when it exits.

* Added functionality to rotate device tokens every one hour.

* Waited until the device is fully unenrolled from the previous MDM to close the migration dialog.

* Ensured Orbit restarts and switches channels when needed, even if the new channel is already installed.

* Added a new flag, `--use-system-configuration`, for Orbit to read configuration values from the system.

* Added `software_update` table implementation to check whether Apple software needs updating.

* Updated Windows MSI installer to use custom actions to remove Orbit files.

* Allowed configuring osquery startup flags from Fleet, with important notes for existing deployments:

This feature requires Orbit to communicate with Fleet. Orbit uses osquery's enroll secret to authenticate and enroll to Fleet.

On environments where an enroll secret has been revoked, Orbit hosts that were deployed with such secret will fail to enroll to Fleet.

This is not a regression, all existing features should work as expected, but we recommend to fix this issue given that we will be adding more features to Orbit that will use the new communication channel.

1. To determine which hosts need to be fixed, run the following query: `SELECT * FROM orbit_info WHERE enrolled = false`.
Hosts not running Orbit will fail to execute such query because the table doesn't exist, those can be ignored.
2. Generate Orbit packages with the new enroll secret.
3. Deploy Orbit packages to the hosts returned in (1).

* Ensured Orbit re-enrolls when encountering a 401/unauthenticated error when communicating with Fleet server endpoints.

## 1.1.0 (Aug 19, 2022)

* Rename `unified_log` table to `macadmins_unified_log` to avoid collision with osquery core. This allows Orbit to support osquery 5.5.0.

## 1.0.0 (July 14, 2022)

- Update the dropdown in Fleet Desktop to show the number of failing policies along with the status.

- Disable the 'Transparency' menu item in Fleet Desktop until the device is successfully connected to the Fleet server.

- Corrected the macOS logging path for Fleet Desktop to `~/Library/Logs`.

- Added cleanup of osquery extension socket to Orbit at startup.

## 0.0.13 (Jun 16, 2022)

- Orbit is now a Universal Binary supporting Intel and M1 on macOS machines without Rosetta.

- Updated the Fleet Desktop "Transparency" menu item to use a custom URL if specified (Premium only).

- Added an early check for updates to Orbit (before sub-systems are started) to improve chances of being able to recover from crashes via updates.

- Added log files for Fleet Desktop logs, located at:
  - macOS: `~/Library/Log`
  - Linux: `$XDG_STATE_HOME`, fallback to `$HOME/.local/state`
  - Windows: `%LocalAppData%`

## 0.0.12 (May 26, 2022)

### This is a security release.

- **Security**: Update go-tuf library to fix [CVE-2022-29173](https://github.com/theupdateframework/go-tuf/security/advisories/GHSA-66x3-6cw3-v5gj). This vulnerability could allow an attacker with network access to perform a rollback attack, forcing Orbit to downgrade to an earlier version. Orbit installations with autoupdate turned on will automatically update, after which the client will no longer be vulnerable.

- Fleet desktop will now notify Premium tier users if policies are failing/passing.

## 0.0.11 (May 10, 2022)

- Change install path to /opt/orbit. Fixes a permissions issue on platforms with SELinux enabled.
  See [fleetdm/fleet#4176](https://github.com/fleetdm/fleet/issues/4176) for more details.

- Remove support for Orbit to use the legacy osqueryd target on macOS. This has been deprecated since introduction of the app bundle support in Orbit 0.0.8.

## 0.0.10 (Apr 26, 2022)

- Revert Orbit osquery remote paths to use `v1`.

## 0.0.9 (Apr 20, 2022)

- Add Fleet Desktop Beta support for Windows.

- Make update interval configurable and increase default from 10s to 15m.

## 0.0.8 (Mar 25, 2022)

- Fix `orbit shell` command to successfully run when Orbit is already running as daemon.

- Add Fleet Desktop Beta support for macOS.

- Support running osquery as an app bundle on macOS.

- Upgrade [osquery-go](https://github.com/osquery/osquery-go) and [osquery-extension](https://github.com/macadmins/osquery-extension) dependencies.

## 0.0.7 (Mar 8, 2022)

- Improve reliability of osquery extension connection at startup.

- Fix orbit not detecting updates at startup when they are published while orbit was not running.

- Create and set log paths for "result" and "status" logs when launching osquery.

## 0.0.6 (Jan 13, 2022)

- Add logging when running as a Windows Service (because Windows discards stdout/stderr).

- Improve flaky startups by adding wait for osquery extension socket.

## 0.0.5 (Dec 22, 2021)

- Fix handling of enroll secrets to address 0.0.4 enrollment issue.

## 0.0.4 (Dec 19, 2021)

- Use `certs.pem` if available in root directory to improve TLS compatibility.

- Use UUID as the default host identifier for osquery.

- Add github.com/macadmins/osquery-extension tables.

- Add support for osquery flagfile (loaded automatically if it exists in the Orbit root).

- Fix permissions for building MSI when packaging as root user. Fixes fleetdm/fleet#1424.
