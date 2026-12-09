# Fleet 5.0.0 | Fleet's AI skill, AI-native configuration profile builder, AI governance, and more...

<!-- <div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/diiD9BhVYms?si=x1XfOhBNdZH5exg_" allowfullscreen></iframe>
</div> -->

Fleet 5.0.0 is now available. See the complete [changelog](https://github.com/fleetdm/fleet/releases/tag/fleet-v5.0.0) or read on for highlights. For upgrade instructions, visit the [upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs. 

Fleet 5 includes breaking changes. Please review [Upgrade to Fleet 5](https://fleetdm.com/guides/upgrade-to-fleet-5) before you upgrade.

## Highlights

- [Fleet's AI skill](#fleets-ai-skill)
- [AI-native configuration profile builder](#ai-native-configuration-profile-builder)
- [AI governance](#ai-governance)
- [Fleet's MCP server](#fleets-mcp-server)
- [A cleaner, more consistent API](#a-cleaner-more-consistent-api)

### Fleet's AI skill

IT admins can now generate configuration profiles, policies, reports, and more with Fleet's AI skill. Use it in Claude, Codex, or Copilot, or from Slack and Microsoft Teams. New GitOps repos get the skill out of the box with `fleetctl new`.

Learn how in the [guide](https://fleetdm.com/guides/connect-your-ai-tool-to-fleet).

GitHub issue: [#54907](https://github.com/fleetdm/fleet/issues/54907)

### AI-native configuration profile builder

IT admins can now generate any kind of configuration profile right in the Fleet UI. Describe what you want in plain English and get a validated profile for Apple and Windows, including ADMX. Android profiles are [coming soon](https://github.com/fleetdm/fleet/issues/54801). Using your company's approved LLM (BYO AI) is also [coming soon](https://github.com/fleetdm/fleet/issues/51815).

Go to the **Add configuration profile** page and enter a prompt. If you already [turned AI features off](https://fleetdm.com/guides/ai-in-fleet#turn-off-ai-features), the profile builder is off too.

GitHub issues: [#51813](https://github.com/fleetdm/fleet/issues/51813), [#51979](https://github.com/fleetdm/fleet/issues/51979)

### AI governance

Security engineers can now see the AI tools in their software inventory and the AI agent sessions on each host. When you investigate suspicious activity on a host, you can see what AI tools were doing there. AI skills in software inventory are [coming soon](https://github.com/fleetdm/fleet/issues/51288).

Open a host's details page to see its AI sessions.

See what AI tools Fleet finds in the [software inventory reference](https://fleetdm.com/guides/software-inventory-reference#ai-tools).

GitHub issues: [#51599](https://github.com/fleetdm/fleet/issues/51599), [#51383](https://github.com/fleetdm/fleet/issues/51383), [#51825](https://github.com/fleetdm/fleet/issues/51825)

### Fleet's MCP server

IT admins can now ask questions about their devices in plain English from Claude, Slack, and more. Fleet's MCP server lets your AI tool look up hosts, check policies, and investigate CVEs, so you get answers without writing SQL or API calls. It's read-only, hosted for you, and on by default in every Fleet instance.

Learn how in the [guide](https://fleetdm.com/guides/connect-your-ai-tool-to-fleet).

GitHub issue: [#44448](https://github.com/fleetdm/fleet/issues/44448)

### A cleaner, more consistent API

Fleet 5 renames and removes some API endpoints, parameters, and YAML keys, so names are consistent across the API and GitOps. For example, the `teams` endpoints and `team_id` parameters are now `fleets` and `fleet_id`.

Fleet 5 includes breaking changes. Please review [Upgrade to Fleet 5](https://fleetdm.com/guides/upgrade-to-fleet-5) before you upgrade.

## Changes

> Fleet 5 includes breaking changes. Review [Upgrade to Fleet 5](https://fleetdm.com/guides/upgrade-to-fleet-5) before you upgrade.

#### Before you upgrade

- Everyone: upgrade to Fleet 4.95.0 or later before upgrading to Fleet 5.
  - Changed new Fleet 5 databases to be created with a single baseline migration instead of replaying every Fleet 4 migration, which makes `fleet prepare db` on an empty database much faster. `fleet prepare db` refuses Fleet 4 databases older than Fleet 4.95.0.
- If you use `fleetctl`, upgrade it to 5 wherever you run it, including CI, when you upgrade your Fleet server.
  - Changed fleetctl 4 to stop with "Fleet 5.x isn't compatible with fleetctl 4.x. Upgrade fleetctl." when it connects to Fleet 5, instead of warning about the version mismatch and continuing. fleetctl now sends a `fleetctl/<version>` User-Agent and an `X-Fleet-Client-Version` header.
- If you use GitOps, make sure your YAML includes every `org_settings` and fleet `settings` value you want to keep, including `smtp_settings`, `gitops`, and `host_expiry_settings`, before you run GitOps with Fleet 5.
  - Changed `fleetctl gitops` to reset every setting omitted from `org_settings` and fleet `settings` to its default. If your YAML doesn't include `smtp_settings`, GitOps clears the SMTP settings and password stored in Fleet. Fleet then stops sending invite, password reset, and multi-factor authentication (MFA) emails, so users who log in with MFA can't log in. Fleet's managed cloud isn't affected, because it doesn't send email through `smtp_settings`. If your YAML doesn't include `gitops`, GitOps mode turns off and the repository URL is removed, so settings can be edited in the Fleet UI again. `fleetctl gitops` warns before resetting `smtp_settings`, `gitops`, or `server_settings` values. Not reset: `server_settings.server_url`, `vulnerability_settings.databases_path`, and `labels`, `software`, and `secrets` when their GitOps mode exception is on (for example, omitted enroll secrets stay valid).
- If you still have 2017 packs, run `fleetctl upgrade-packs` with fleetctl 4 against your Fleet 4 server before upgrading, and apply the output to convert them to reports.
  - Removed 2017 packs. Hosts no longer receive 2017 packs in their osquery config, and performance stats for 2017 packs are no longer stored. Upgrading drops the `packs`, `pack_targets`, and `scheduled_queries` tables and logs the names of any 2017 packs it deletes.
- If your server configuration or environment variables set `osquery_enable_async_host_processing`, an `osquery_async_host_*` option, `osquery_min_software_last_opened_at_diff`, or `upgrades.allow_missing_migrations` (`FLEET_UPGRADES_ALLOW_MISSING_MIGRATIONS`), remove them in the same deploy that upgrades to Fleet 5. Fleet fails to start if one is still set.
  - Removed the experimental async host processing mode and these server configuration options. Fleet now updates a software item's last opened time when a host reports a time at least 5 seconds later than the stored one, and `fleet serve` no longer starts until `fleet prepare db` has run all database migrations.
- If your identity provider sends the `FLEET_JIT_USER_ROLE_TEAM_<FLEET_ID>` SAML attribute for just-in-time (JIT) user provisioning, rename it to `FLEET_JIT_USER_ROLE_FLEET_<FLEET_ID>` before upgrading.
  - Changed Fleet to ignore the old attribute. A new user whose fleet roles come only from the old attribute is created as a global observer. An existing user whose login response has only old attributes keeps their current roles, and one whose response mixes old and new attributes loses the fleets sent only through the old attribute.
- If any of your fleets have a name with no letters or numbers, or a name that matches another fleet's name or a reserved name when letter case, accents, whitespace, punctuation, symbols, and emoji are ignored, rename them before upgrading, so Fleet doesn't rename them. If you upgrade first, update any GitOps YAML that refers to a renamed fleet by name, or your GitOps runs fail.
  - Changed fleet names to require at least one letter or number, to be distinct from other fleets' names under that comparison, and to not match a reserved name ("Unassigned", "All fleets", "No team", or "All teams") under it either (for example, `Un-assigned`). The REST API, `fleetctl apply`, and `fleetctl gitops` enforce these rules. When upgrading, existing fleets that break them are renamed by adding a number (for example, `workstations! 2` or `Un-assigned 2`). The oldest fleet keeps its name, and Apple Business and VPP settings show the new names.
- If you use the manual enrollment profile endpoint, set `mdm.apple_scep_static_challenge_enabled` (`FLEET_MDM_APPLE_SCEP_STATIC_CHALLENGE_ENABLED`) to `true`.
  - Changed Apple static SCEP challenges to be off by default. `GET /enrollment_profiles/manual` now returns an error, and manual enrollment profiles downloaded before the upgrade stop working for new enrollments.
- If you added the `COMPANION_APP` role or `extensionConfig` to an Android app's configuration in Fleet 4.94.0, remove them before upgrading. Otherwise, saving that configuration, including GitOps runs, will fail.
  - Changed Android app configuration to refuse the `COMPANION_APP` role and `extensionConfig` when the configuration is saved. Google always rejects them because Fleet's agent is the companion app.

#### Teams are now fleets

- Removed the `teams` API paths. `POST /api/v1/fleet/spec/teams`, `/api/v1/fleet/teams` and the paths under it (`/{id}`, `/{id}/agent_options`, `/{id}/secrets`, and `/{id}/users`), `PATCH /api/v1/fleet/vpp_tokens/{id}/teams`, and the policy and schedule paths under `/api/v1/fleet/team/{fleet_id}` and `/api/v1/fleet/teams/{fleet_id}` now return `410 Gone` with a link to the Fleet 5 migration guide. Use the same paths with `fleets` instead of `teams`, and `/api/v1/fleet/policies` and `/api/v1/fleet/reports` for policies and schedules.
- Changed REST API requests that send a removed team name, which Fleet 4 still accepted, to fail with a 422 that links to the Fleet 5 migration guide. This covers the `team_id` and `team_name` query parameters and sort keys, the `team_id`, `team_ids`, `teams`, and `team` body keys, the `team_id` form field of file uploads, the old Apple Business and VPP token keys in `PATCH /config` (`macos_team`, `ios_team`, `ipados_team`, `byod_team`, and `teams`), and the `team` type in `POST /translate`. Use the matching `fleet` names instead.
- Changed fleet 0's name from `"No team"` to `"Unassigned"` in responses: `GET` and `PATCH /api/latest/fleet/fleets/0`, the fleet names in `GET /api/latest/fleet/ab_tokens` and `GET /api/latest/fleet/vpp_tokens`, the `fleet_name` in activity details, and error messages. Requests that use `"No team"` or `"All teams"` as a fleet name now fail with a 422 that links to the Fleet 5 migration guide. This covers `POST /api/latest/fleet/spec/certificates`, `POST /api/latest/fleet/spec/policies`, and the `apple_business` and `volume_purchasing_program` fleets in `PATCH /api/latest/fleet/config`. Use `"Unassigned"` and `"All fleets"` instead.
- Changed GitOps files that use the removed team keys to fail with a link to the Fleet 5 migration guide. The removed keys are `team_settings`, `macos_team`, `ios_team`, `ipados_team`, and `byod_team` under `apple_business`, and `teams` under `volume_purchasing_program`. Use `settings`, `macos_fleet`, `ios_fleet`, `ipados_fleet`, `byod_fleet`, and `fleets`. `fleetctl apply` specs with `kind: team`, or with a `team` key in a fleet spec, fail the same way. Use `kind: fleet` and `fleet`. `fleetctl apply` specs with `kind: user_roles` fail too when they use `teams` or `team` instead of `fleets` and `fleet`. GitOps files named `no-team.yml`, or with `name: No team`, fail too. Use `unassigned.yml` and `name: Unassigned`. So do `"No team"` and `"All teams"` as fleet names under `apple_business` and `volume_purchasing_program`. Use `"Unassigned"` and `"All fleets"`. `fleetctl get fleets` now prints only the `fleet` key in its spec.
- Removed the `--team` flag from `fleetctl report`, `fleetctl user create` (along with its `-t` shorthand), `fleetctl generate-gitops`, `fleetctl hosts transfer`, `fleetctl run-script`, `fleetctl get reports`, `fleetctl get labels`, `fleetctl get hosts`, and `fleetctl get software`, the `--policies-team` flag from `fleetctl apply`, and the `--delete-other-teams` flag and `DELETE_OTHER_TEAMS` environment variable from `fleetctl gitops`. Using one now fails with a message that links to the Fleet 5 migration guide. Use `--fleet`, `--policies-fleet`, `--delete-other-fleets`, and `DELETE_OTHER_FLEETS` instead. `fleetctl generate-gitops` also no longer accepts `no-team` as the value of `--fleet`. Use `unassigned`.
- Removed `fleetctl get teams` (and its `team` and `t` aliases). Use `fleetctl get fleets` instead. `fleetctl get reports` now labels its column `fleet` instead of `team` and shows "All fleets" for global reports. Other fleetctl output, and the Fleet MCP server's tool descriptions and log fields (`fleet_id` instead of `team_id`), now say "fleet" instead of "team".
- Renamed the activity types `created_team`, `deleted_team`, `applied_spec_team`, `changed_user_team_role`, and `deleted_user_team_role` to `created_fleet`, `deleted_fleet`, `applied_spec_fleet`, `changed_user_fleet_role`, and `deleted_user_fleet_role`. This changes the `type` in the activities webhook, in audit logs, in `GET /api/v1/fleet/activities`, and the `activity_type` filter. A database migration renames the type of existing activities.
- Changed activity details to use `fleet_id`, `fleet_name`, and `fleets` instead of `team_id`, `team_name`, and `teams`, with no copy under the old names. This changes `details` in the activities webhook, in audit logs, and in `GET /api/v1/fleet/activities` and `GET /api/v1/fleet/hosts/:id/activities`. Activities stored before Fleet 5 are returned with the new names. The `team_id` parameter in a stored `software_icon_url` is not changed.
- Renamed server log fields that named a team: `team_id` and `teamID` are now `fleet_id`, `team_name` is now `fleet_name`, `teams` is now `fleets`, and `team_count` is now `fleet_count`. Update any log alerts, dashboards, or queries that filter on the old fields. Error messages, log messages, and `fleet serve --help` text now say "fleet" instead of "team".
- Removed the redirects from the old `/settings/teams` pages to `/settings/fleets`, and the redirect from the `?team_id=` URL parameter to `?fleet_id=`. Bookmarks to the old `/settings/teams` pages now show a 404, and the `team_id` parameter no longer selects a fleet.

#### Queries are now reports

- Removed the deprecated `/api/v1/fleet/queries`, `/api/v1/fleet/spec/queries`, and `/api/v1/fleet/hosts/:id/queries` endpoints (and the paths under them), `DELETE /api/v1/fleet/reports/id/:id`, and `POST /api/v1/fleet/reports/run_by_names`. They now return `410 Gone` with a link to the Fleet 5 migration guide. Use the equivalent `/reports` endpoints, `DELETE /api/v1/fleet/reports/:id`, and `POST /api/v1/fleet/reports/run_by_identifiers` instead. API-only users' access to `GET /api/v1/fleet/queries/run` and `DELETE /api/v1/fleet/reports/id/:id` moves to `GET /api/v1/fleet/reports/run` and `DELETE /api/v1/fleet/reports/:id`.
- Removed "Delete report by name" and moved "Delete report by ID" to `DELETE /api/v1/fleet/reports/:id`. `DELETE /api/v1/fleet/reports/:name` and `DELETE /api/v1/fleet/queries/:name` now return 410 with a link to the Fleet 5 upgrade guide. For a report whose name is only digits (for example `42`), `DELETE /api/v1/fleet/reports/42` deletes the report with that ID instead. API-only users with "Delete report by name" get "Delete report by ID".
- Removed deprecated API keys that were returned next to their replacements. Report endpoints return and accept `report_id`, `report_ids`, `reports`, `inherited_report_count`, and `live_report_results` instead of `query_id`, `query_ids`, `queries`, `inherited_query_count`, and `live_query_results`, and requests that send the old names get a 422 error. `GET`, `POST`, and `PATCH /api/v1/fleet/reports/:id` return the report only under `report`, not also under `query`.
- Removed `mia_count` from `GET /api/v1/fleet/host_summary` (use `missing_30_days_count`) and `host_hostname` from live report result rows (use the row's `host_display_name` or the result's `host` object).
- Renamed the `server_settings` keys `live_query_disabled`, `query_reports_disabled`, and `query_report_cap` to `live_reporting_disabled`, `discard_reports_data`, and `report_cap` in the API, GitOps YAML, and `fleetctl`. The old names are rejected, and a database migration moves the saved values.
- Changed host details `pack_stats` to return `report_stats`, `scheduled_report_name`, `scheduled_report_id`, and `report_name` only, not also `query_stats`, `scheduled_query_name`, `scheduled_query_id`, and `query_name`. The schedule endpoints return `report_name` only, not also `query_name`.
- Changed `POST /api/v1/fleet/reports`, `PATCH /api/v1/fleet/reports/:id`, and `POST /api/v1/fleet/spec/reports` (`fleetctl apply`) to return an error when a built-in label is specified in `labels_include_any` or `labels_include_all`. Use `platform` to target specific platforms, or create a custom label. Upgrading removes built-in labels from the targets of existing reports, so reports that targeted only built-in labels now target all hosts. The affected report IDs are logged during `fleet prepare db`.
- Removed the schedule endpoints deprecated since Fleet 4.35: `/api/v1/fleet/global/schedule`, `/api/v1/fleet/global/schedule/:id`, `/api/latest/fleet/schedule`, `/api/latest/fleet/schedule/:id`, `/api/v1/fleet/fleets/:fleet_id/schedule`, and `/api/v1/fleet/fleets/:fleet_id/schedule/:report_id`. They now return `410 Gone` with a link to the Fleet 5 migration guide. Schedule reports with the reports endpoints instead by setting `interval`, `platform`, `min_osquery_version`, and `logging` on the report.
- Removed the packs API endpoints (`/api/v1/fleet/packs`, `/api/v1/fleet/spec/packs`, and the paths under them), which now return `410 Gone` with a link to the Fleet 5 migration guide, and the v1-only pack routes under `/api/v1/fleet/schedule`, which now return 404 or 405. Also removed the `packs` field from host details, My device, and report API responses, the hidden packs pages in the UI, and `fleetctl get packs` and `fleetctl upgrade-packs`, which now fail with a link to the guide. `fleetctl apply` rejects files that contain a `kind: pack` spec the same way.

#### Policies

- Changed policies to have one automation, chosen from an Automation dropdown, and combined the "All fleets", "Unassigned", and fleet policy APIs into the `/policies` endpoints.
- Removed the per-fleet and "All fleets" policy endpoints, `failing_policies_webhook.policy_ids`, the `calendar_events_enabled`, `conditional_access_enabled`, and `patch_software_title_id` policy request fields, and the undocumented `report_id` field that created a policy from an existing report. Use the `/policies` endpoints and `automation_type` instead.

#### MDM and setup experience

- Renamed Apple Business Manager (ABM) to Apple Business (AB) in the REST API, GitOps YAML, `fleetctl`, the server configuration, and the UI, and removed the old names. For example, the `/abm_tokens` endpoints are now `/ab_tokens`, `mdm.apple_business_manager` is now `mdm.apple_business`, `fleetctl generate mdm-apple-bm` is now `fleetctl generate mdm-ab`, and the `mdm.apple_bm_*` server options are now `mdm.apple_business_*`. Fleet doesn't start if an old server option is still set.
- Removed `macos_setup` in favor of `setup_experience`, and its deprecated subkeys in favor of their newer names: `bootstrap_package` is now `macos_bootstrap_package`, `macos_setup_assistant` is now `apple_setup_assistant`, `enable_release_device_manually` is now `apple_enable_release_device_manually`, `manual_agent_install` is now `macos_manual_agent_install`, and `script` is now `macos_script`.
- Renamed `require_all_software_macos`, `require_all_software_windows`, and `enable_recovery_lock_password` to `macos_require_all_software`, `windows_require_all_software`, and `macos_recovery_lock_password_enabled`, and the Windows MDM settings `windows_enabled_and_configured` and `windows_migration_enabled` to `windows_mdm_enabled` and `windows_mdm_migration_enabled`, in the REST API, GitOps YAML, and `fleetctl`. API requests that use the old names now get a 422 error, and GitOps and `fleetctl apply` runs that use them fail. Both point to the Fleet 5 migration guide. Saved settings keep their values after the upgrade.
- Renamed the managed local account settings under `setup_experience`: `enable_managed_local_account` (and its `enable_create_local_admin_account` alias) is now `macos_managed_local_account_enabled`, and `end_user_local_account_type` is now `macos_end_user_local_account_type`. The Windows setting moved from `windows_settings.enable_managed_local_account` to `setup_experience.windows_managed_local_account_enabled`, and the Update setup experience endpoint now accepts it. The old names return an error, and existing values are migrated.
- Changed `PATCH /api/v1/fleet/setup_experience` to no longer accept `enable_release_device_manually` and `manual_agent_install` (use `apple_enable_release_device_manually` and `macos_manual_agent_install`). The old names are rejected.
- Removed the deprecated MDM setting names `macos_settings` (use `apple_settings`) and `custom_settings` (use `configuration_profiles`) from the API, GitOps YAML, and `fleetctl`. The old names are rejected, and a database migration moves the saved values. Host details return `mdm.apple_settings` only, not also `mdm.macos_settings`.
- Removed the `bootstrap_package` and `macos_settings` host filters from `GET /api/v1/fleet/hosts` and the other host list endpoints (use `macos_bootstrap_package` and `apple_settings`). The old names are rejected.
- Removed the deprecated `/api/v1/fleet/mdm/...` aliases of endpoints that moved out of `/mdm`, such as `/mdm/commands`, `/mdm/profiles`, `/mdm/bootstrap`, and `/mdm/setup/eula`, and the deprecated `/mdm/apple/profiles`, `/mdm/apple/commands`, `/mdm/apple/filevault/summary`, `PATCH /mdm/apple/settings`, `POST /mdm/apple/request_csr`, `POST /mdm/apple/dep/key_pair`, and `POST /mdm/apple/enqueue` endpoints. They now return 410.
- Removed the deprecated Puppet module and its `POST /api/v1/fleet/mdm/apple/profiles/preassign` and `POST /api/v1/fleet/mdm/apple/profiles/match` endpoints, the undocumented `/api/v1/fleet/mdm/apple/installers` endpoints, and the `/api/mdm/apple/installer` download endpoint. They now return 410. Also removed the undocumented `GET /api/v1/fleet/mdm/apple/devices` endpoint, which now returns a 404. Use `GET /api/v1/fleet/hosts` to list hosts and their MDM enrollment status.
- Changed `GET /api/v1/fleet/commands` (and `GET /api/v1/fleet/mdm/commands`) to require `host_identifier` and return a 400 error without it.
- Removed configuration profiles, scripts, setup experience items (bootstrap package, setup assistant, and script), and VPP token assignments from the config and fleet settings. They're no longer saved, returned by the config and fleet API endpoints or `fleetctl get config` and `fleetctl get fleets`, or accepted by `PATCH /config` and fleet specs (except the bootstrap package URL and VPP assignments, which are used for that request only). Each item is applied, read, and deleted through its own endpoint.
- Removed the deprecated `labels` field from `POST /api/v1/fleet/configuration_profiles`. Use `labels_include_all` instead.
- Removed the `$FLEET_VAR_HOST_END_USER_EMAIL_IDP` variable. Configuration profiles, managed app configurations, and DigiCert and EJBCA certificate authority fields that use it are rejected. Use `$FLEET_VAR_HOST_END_USER_IDP_USERNAME` instead.
- Removed the `windows` parameter from `POST /api/v1/fleet/hosts/:id/wipe`. Requests that still send it fail with 422. Windows hosts are always wiped with `doWipeProtected`.
- Changed locking an Android host to reset its PIN to a Fleet-generated one that fits the host's password policy and lock the device as soon as it receives the command, instead of sending a lock the end user can undo with their own PIN. `POST /api/v1/fleet/hosts/:id/lock?view_pin=true` returns the new PIN for Android hosts.

#### Hosts and operating systems

- Changed host API responses (list hosts, get host, get host by identifier, get host by Fleet Desktop token, the device health report, list label's hosts, search targets, and the hosts CSV report) to return the operating system as `os_name` and `os_version`, the same values the list hosts `os_name` and `os_version` filters accept. `os_version` keeps its key but now holds only the version (for example `15.2` instead of `macOS 15.2`). Arch Linux ARM hosts return their own name and version (`Arch Linux ARM` and `rolling`), while list operating systems keeps counting them under Arch Linux.
- Changed Windows operating system names to no longer start with "Microsoft" in the API (for example `Windows 11 Pro 24H2`): host `os_name`, and `os_name` in list operating systems, get operating system version, and get vulnerability. The `os_name` filters still accept names that start with "Microsoft".
- Changed list operating systems, get operating system version, and get vulnerability to return each operating system's name and version as `os_name` and `os_version`. `name`, `name_only`, and `version` are removed. List operating systems sorts by version with `order_key=os_version`, and `order_key=version` now returns a 422 that links to the Fleet 5 migration guide.
- Changed CachyOS and Omarchy hosts to have their own operating systems in list operating systems and **Software > OS** (for example `Omarchy` `4.0.0`), instead of being counted under Arch Linux. Hosts move the next time they report their operating system, and the counts follow on the next hourly aggregation. Arch Linux ARM hosts are still counted under Arch Linux, whose `platform` is now always `arch`.
- Removed the `GET /api/v1/fleet/hosts/identifier/:identifier` and `POST /api/v1/fleet/hosts/identifier/:identifier/query` endpoints. The paths now return 410. Use `GET /api/v1/fleet/hosts/:id` and `POST /api/v1/fleet/hosts/:id/query`, which accept a host ID or a host identifier (serial number, UUID, or hostname). API-only users granted a removed endpoint are granted its replacement instead. GitOps users can no longer look up a host ID by identifier.
- Changed host lookups by identifier to no longer match a host's osquery host ID or node key. This applies to `GET /api/v1/fleet/hosts/:id`, `POST /api/v1/fleet/translate`, and the hosts targeted by `POST /api/v1/fleet/reports/run_by_identifiers` (`fleetctl query --hosts`).
- Changed `fleetctl get host`, `fleetctl mdm run-command`, `fleetctl mdm lock`, `fleetctl mdm unlock`, `fleetctl mdm clear-passcode`, `fleetctl mdm wipe`, and `fleetctl run-script` to also accept a host ID, and to resolve a host the same way as `GET /api/v1/fleet/hosts/:id`: a host ID takes priority, followed by serial number, UUID, and hostname. A number that is a host ID no longer matches another host's serial number, UUID, or hostname.
- Removed the deprecated `POST /api/v1/fleet/hosts/:id/configuration_profiles/resend/:profile_uuid` and `GET /api/v1/fleet/scripts/batch/summary/:batch_execution_id` endpoints. The paths now return 410. Use `POST /api/v1/fleet/hosts/:id/configuration_profiles/:profile_uuid/resend` and `GET /api/v1/fleet/scripts/batch/:batch_execution_id` instead.
- Removed the deprecated `software_id` filter from `GET /api/v1/fleet/hosts`, `GET /api/v1/fleet/hosts/count`, `GET /api/v1/fleet/hosts/report`, and `GET /api/v1/fleet/labels/:id/hosts` in favor of `software_version_id`.
- Removed `all_linux_count` from the `GET /api/v1/fleet/host_summary` response. To count Linux hosts, use `GET /api/v1/fleet/hosts/count` with the built-in "All Linux" label.

#### Software and labels

- Removed the deprecated `GET /software`, `GET /software/:id`, and `GET /software/count` endpoints.
- Removed the deprecated `browser` field from host software, software title, and software version API responses (and `fleetctl get software` output). Use `extension_for` instead.
- Added `app_store_apps` and removed `app_store_app` in `GET /api/v1/fleet/software/titles`. Removed `app_store_app` from `GET /api/v1/fleet/software/titles/:id` and `GET /api/v1/fleet/hosts?software_title_id=`.
- Removed the deprecated `software_package` object from `GET /software/titles`, `GET /software/titles/:id`, and the `software_title` object on `GET /hosts?software_title_id=`. Use `packages` instead.
- Removed support for a single package YAML file reference in `software.packages`.
- Removed the `ubuntu` and `centos` platform options for dynamic labels. Use `linux` instead. Existing labels that target `ubuntu` or `centos` are migrated to `linux` and their queries now run on all Linux hosts. Update their queries to only match Ubuntu or CentOS hosts if needed.
- Changed manual labels to no longer match hosts by `hostname`. In GitOps and `fleetctl apply`, a label's `hosts` match `hardware_serial`, `uuid`, or `id`. In `POST /api/v1/fleet/labels` and `PATCH /api/v1/fleet/labels/:id`, `hosts` match `hardware_serial` or `uuid` (or use `host_ids`), and no longer match the undocumented node key and osquery host ID either. An identifier that isn't one of these now matches no host.
- Removed the delete label by name API endpoint (`DELETE /api/v1/fleet/labels/:name`). The path now returns 410. Use delete label by ID (`DELETE /api/v1/fleet/labels/id/:id`) instead. `fleetctl gitops` deletes labels by ID.

#### Settings, permissions, and validation

- Changed `PATCH /api/v1/fleet/config` and `fleetctl gitops` to require `smtp_settings.password` when changing the SMTP `server`, `port`, `user_name`, or `authentication_type`, so the stored password is never sent to a different SMTP server. A blank `smtp_settings.password` keeps the password stored in Fleet when those settings don't change.
- Removed the deprecated `org_logo_url` and `org_logo_url_light_background` settings from the REST API, GitOps YAML (`org_settings.org_info`), and `fleetctl`. Use `org_logo_url_dark_mode` and `org_logo_url_light_mode` instead. API requests and `fleetctl apply` runs that use the old names now get a 422 error, and GitOps runs that use them fail. Both point to the Fleet 5 migration guide. Saved logos are kept after the upgrade.
- Removed support for the `features.detail_query_overrides` setting. Fleet now rejects it in `PATCH /api/v1/fleet/config` and GitOps, and ignores overrides saved by earlier versions.
- Removed the `server_settings.scripts_disabled` setting.
- Removed the public `/version` endpoint, which showed the Fleet server version without logging in. It now returns a 410. Use the authenticated `GET /api/v1/fleet/version` endpoint instead, or `/healthz` for health checks.
- Changed users with the GitOps role to no longer be able to run, cancel, or enqueue MDM commands (including lock, unlock, wipe, turning off MDM, and password rotations), get a host, delete hosts, or transfer hosts between fleets, via the REST API or `fleetctl`. These requests return a 403 with a link to the Fleet 5 upgrade guide.
- Changed certificate authority (CA) names to be unique across all CA types, without regard to case. CAs that already share a name keep working, but neither can be edited, in the UI, API, or GitOps, until one of them is renamed. The certificate authorities page shows a warning for them.
- Changed `fleetctl gitops` and `PATCH /api/latest/fleet/config` to reject a `volume_purchasing_program` that lists the same VPP token more than once. Previously, Fleet kept only the last entry, so fleets named only in earlier entries lost the token and their App Store apps from it.

#### fleetctl

- Removed `fleetctl delete`. It now fails with a link to the Fleet 5 upgrade guide. Delete reports and labels in the UI, with the REST API, or with GitOps instead.
- Removed `POST /api/v1/fleet/users/roles/spec`, support for `kind: user_roles` in `fleetctl apply`, and `fleetctl user create-users` and `fleetctl user delete-users`. The endpoint returns `410 Gone` and the commands fail, both with a link to the Fleet 5 upgrade guide. Use `PATCH /api/v1/fleet/users/:id`, `fleetctl user create`, and `fleetctl user delete` instead.
- Changed the names of the files `fleetctl package` generates to `fleet-<platform>-<arch>-<fleet>.<ext>`, for example `fleet-macos-workstations.pkg`, `fleet-windows-arm64-workstations.msi`, and `fleet-linux-amd64.deb`. The fleet name is added when fleetctl is logged in to the server in `--fleet-url` and the enroll secret belongs to a fleet, followed by the fleet ID if another fleet's name would give the same file name. Scripts that expect `fleet-osquery*` file names need to be updated, or can choose the name with `--outfile`.
- Updated `fleetctl` installed with npm to require Node.js 22 or later. On older Node.js versions, it now prints instructions for installing `fleetctl` without npm.

#### Activities

- Changed report activity details to use `report_id`, `report_ids`, `report_name`, and `query` instead of `query_id`, `query_ids`, `query_name`, and `query_sql`. Activities stored before Fleet 5 are returned with the new names.
- Removed the `enabled_macos_disk_encryption` and `disabled_macos_disk_encryption` activity types, which Fleet stopped creating in v4.92, from API responses and their associated activity feed filters. These are now listed as `edited_disk_encryption_settings` with `fleet_id`, `fleet_name`, and a `null` `platform`, because one setting covered every platform before 4.92.
- Renamed the `viewed_host_recovery_lock_password` activity type to `read_host_recovery_lock_password` so it follows the same pattern as `read_host_disk_encryption_key`. This changes the `type` in the activities webhook, in audit logs, in `GET /api/v1/fleet/activities` and `GET /api/v1/fleet/hosts/:id/activities`, and the `activity_type` filter.

#### Server, fleetd, and conditional access

- Removed Elastic APM support. If `logging.tracing_type` is set to `elasticapm`, Fleet now turns tracing off and logs a warning at startup. Use OpenTelemetry instead.
- Changed OpenTelemetry span names and the `http.route` attribute for Fleet API requests to no longer contain router regex syntax. For example, `GET /api/{fleetversion:(?:v1|2022-04|latest)}/fleet/hosts/{id:[0-9]+}/reports` is now `GET /api/_version_/fleet/hosts/{id}/reports`. Update any dashboards or alerts that filter on the old names.
- Removed support for Kolide's launcher agent. Fleet no longer runs a gRPC server, so hosts running launcher can no longer enroll or check in. Replace launcher with fleetd.
- Changed Fleet to let fleetd rename its Windows Installed apps entry to "Fleet" and its Linux process to `fleet`, instead of "Fleet osquery" and `orbit`. The Windows software title on servers upgraded from Fleet 4 stays "Fleet osquery". Policies and scripts that match the old names need the new ones.
- Changed Microsoft Entra conditional access for macOS hosts to require the Platform SSO profile to allow `com.fleetdm.orbit` in `ExtensionData` > `AppAllowList`. Until it does, Fleet doesn't report the host's compliance to Intune. After upgrading, macOS hosts, and hosts that shared an Entra device ID with another host, report their Entra device ID again on their next check-in. An Entra device ID can now belong to only one host. To move it to another host (for example, after re-enrolling a device as a new host), delete the old host in Fleet.
- Changed Okta conditional access profiles for macOS and Windows to use a one-time challenge per host (`$FLEET_VAR_CONDITIONAL_ACCESS_SCEP_CHALLENGE`) instead of a global enroll secret, which is no longer needed to get the profiles. To switch, copy and redeploy them from **Settings > Integrations > Conditional access**. Profiles already deployed with a global enroll secret keep working only for hosts enrolled in Fleet MDM. Fleet now refuses the global enroll secret for hosts not enrolled in Fleet MDM, and for hosts whose platform has `mdm.apple_one_time_enroll_secrets` or `mdm.windows_one_time_enroll_secrets` turned on, as it does for fleetd enrollment.

### IT Admins

- Added an AI-native configuration profile builder to the **Add configuration profile** page. Describe the settings you want in plain English and Fleet generates a validated profile for Apple and Windows, including ADMX. The builder isn't shown in GitOps mode or when AI features are turned off.
- Added links to the AI profile builder on the macOS, iOS, iPadOS, and Windows tabs of **Controls > OS updates** (Fleet Premium), and made the builder open with Windows selected when it is linked to with `platform=windows`.
- Redesigned the dashboard: moved activity to the top of the page, grouped vulnerability exposure with vulnerable software and hosts enrolled with hosts online, changed vulnerability exposure to a line chart, and added numbered pagination to vulnerable software.
- Added Reset for Windows hosts, in the host Actions menu, as `POST /api/v1/fleet/hosts/:id/reset`, and as `fleetctl mdm reset`. Reset erases the host so it can be given to another end user, and keeps the provisioning packages it was set up with. Fleet clears the previous end user when the host comes back, and logs a failed reset when Windows rolls back an interrupted one.
- Added a **View unlock PIN** action and modal for Android hosts, and the `viewed_host_unlock_pin` activity in the global and host activity feeds.
- Added Android support to `POST /api/v1/fleet/hosts/:id/unlock`. It returns the unlock PIN and the time the device acknowledged the lock (`locked_at`) without sending a command, and logs a new `viewed_host_unlock_pin` activity.
- Added `mdm.android_one_time_enroll_secrets`. When enabled, the Fleet Android agent's managed configuration carries a per-device, single-use enroll secret instead of the fleet's shared enroll secret, and a shared enroll secret can no longer enroll as an existing Android host or with the ID of an Android device Fleet manages. When a shared or already used secret is refused for an Android host, Fleet sends the device a new secret.
- Updated `GET /api/v1/fleet/hosts/:id` to also accept a host's serial number, UUID, or hostname. A host ID takes priority, followed by serial number, UUID, and hostname.
- Updated `POST /api/v1/fleet/hosts/:id/query` and the documented `GET /api/v1/fleet/hosts/:id/...` endpoints (health, mdm, macadmins, software, encryption_key, recovery_lock_password, certificates, configuration_profiles, activities, activities/upcoming, managed_account_password, reports, reports/:report_id, scripts, ai_sessions, ai_sessions/:ai_session_id, and ai_sessions/:ai_session_id/events) to also accept a host's serial number, UUID, or hostname.
- Allowed labels on different fleets to have the same name. A label's name must be unique among the labels a fleet can see (its own labels and global labels), so a global label can't share a name with any fleet's label.
- Allowed assigning the global GitOps role to API-only users in Fleet Free.

### Security Engineers

- Added AI sessions (Fleet Premium): Fleet collects AI coding agent sessions and their tool calls from hosts running fleetd, and shows them in a new "AI sessions" card on the Host details page (admins and maintainers only).
- Added a "Store host AI sessions" option under **Settings > Organization settings > Advanced options** (`server_settings.ai_sessions_disabled`) and the `osquery.ai_session_max_tool_calls` and `osquery.ai_session_max_tool_calls_per_refresh` server options.
- CIS Benchmark policies are now free and live in [`docs/solutions/cis/`](https://github.com/fleetdm/fleet/tree/main/docs/solutions/cis), updated to the latest CIS benchmarks. macOS 26 is added, and macOS 13 and 14 are removed. Some policy names changed to match the new CIS wording. If your GitOps repo has copies of these policies, renamed policies are deleted and recreated, and start with no results, when you copy in the new files. Run `fleetctl gitops --dry-run` first to see which policies change.
- Changed Go toolchain installs (Homebrew `go` and `go@*`, Arch Linux `go`, and the Windows Go installer) to be checked against the Go vulnerability database instead of NVD. This fixes the false positive CVE-2023-49292 on Homebrew Go, which was matched to the unrelated `ecies/go` library, and reports Go standard library and toolchain CVEs as soon as the Go team publishes them.

### Bug fixes and improvements

- Added REST API endpoints to list a host's AI sessions, get one session, and list a session's tool calls.
- Updated the "Learn more" links under macOS and Windows on **Controls > OS updates** to open the end user experience section of the "Enforce OS updates" guide.
- Made the screenshot in the **End user experience** section on **Controls > OS updates** fill the full width of its card.
- Removed the platform filter, host count cards, operating systems card, and Munki card from the dashboard. Links to `/dashboard/<platform>` now redirect to `/dashboard`.
- Changed pages to wait for their data and then fade in once, instead of sections appearing one at a time, and to use a single loading spinner in one position.
- Changed the dashboard's vulnerability exposure chart to show one point per day. On instances with many hosts, the chart now loads the days it can compute in about 10 seconds, spread over the last 30 days, instead of failing to load.
- Changed `GET /api/v1/fleet/charts/cve` with `resolution=24` to return the days it can compute in about 10 seconds. The days returned always include the most recent one and are spread over the range requested, so the response can hold fewer points than `days`.
- Updated the Wipe dialog to explain when to wipe and when to reset, for every platform.
- Added `mdm.unlock_pin_available` to Android host details.
- Changed Android hosts so they can't be locked while a Clear passcode is pending, and their passcode can't be cleared while a lock is pending.
- Changed Fleet to record AMAPI's command error code (for example `INVALID_VALUE`) instead of a numeric status code when an Android device rejects a command, and to mark the command as failed even when AMAPI reports the failure only through that code.
- Updated `fleetctl mdm lock` output for Android hosts to point at `fleetctl mdm unlock`, and `fleetctl mdm unlock` to print the unlock PIN and the time the Android host was locked.
- Updated the Lock modal copy for Android (BYOD and company-owned), and updated the Lock and Unlock modal copy for macOS, iOS/iPadOS, Windows, and Linux.
- Added an "Unenroll pending" label on Host details for personally-owned (BYOD) Android hosts while an Unenroll or Wipe is waiting for the device to come online.
- Added "Valid for 1 hour" below the QR code on the company-owned Android enrollment page.
- Improved how Fleet validates Android MDM notifications from Google before it updates hosts and commands.
- Made host lookups by identifier resolve in a consistent priority order and use database indexes instead of scanning the `hosts` table.
- Changed host lookups by identifier, including `POST /api/v1/fleet/translate`, to return the newest host when several hosts share the identifier, instead of the oldest.
- Changed `GET /api/v1/fleet/commands` to return 404 for a host outside the user's fleets, the same as for a host that doesn't exist.
- Changed list operating systems' `platform` filter to also accept a Linux distribution's platform, such as `ubuntu`, `arch`, `cachyos`, or `omarchy`.
- Added `vpp_token` to `app_store_apps` in `GET /api/v1/fleet/software/titles/:id`.
- Added in-house apps, `fleet_maintained_app_id`, and `install_during_setup` to `packages` in software title responses, and added `package` to host and device software responses.
- Changed software version vulnerabilities to be listed in order of CVE ID.
- Changed `fleetctl get software --versions` to warn when the list is truncated to the first page of results.
- Added `gitops` and `smtp_settings` to `fleetctl generate-gitops` output.
- Changed `GET /api/v1/fleet/config` to return `smtp_settings` (with the password masked) to users with the global GitOps role.
- Changed `fleetctl gitops` to list each certificate authority that it adds, updates, or deletes, including with `--dry-run`.
- Changed Fleet to send hosts the bootstrap package URL `/api/latest/fleet/bootstrap?token=` during enrollment. `GET /api/latest/fleet/mdm/bootstrap?token=` still works for hosts that were sent the old URL.
- Changed Windows configuration profiles that use a Fleet-proxied SCEP certificate to report why Fleet couldn't get the CA certificate from the certificate authority (for example, "SCEP GetCACert failed: HTTP 404") when the failure happens after the host acknowledged the profile, instead of "Fleet did not detect the SCEP certificate on the host after profile was delivered."
- Changed a Mac that's assigned to Fleet in Apple Business but enrolls manually to be reported with `installed_from_dep: false` in the `mdm_enrolled` activity, and to get the manual enrollment steps instead of the automatic ones.
- Changed Apple hosts assigned to Fleet in Apple Business, or already enrolled as company-owned, to no longer be marked as personal at check-in.
- Spread iOS/iPadOS hourly refetches across a 1-minute cron (up to 1,000 devices per run, longest-waiting first) instead of sending every due device its refetch commands at once.
- Changed Apple MDM check-ins and command reports with a ':' in the device's UDID or enrollment ID to be rejected.
- Updated fleetd enrollment so that an Apple host that already has a hardware UUID is matched by hardware serial only when the enrolling UUID is the same.
- Updated `POST /api/fleet/orbit/luks_data` to return a 400 for hosts on platforms that don't support LUKS disk encryption.
- Changed custom SCEP proxy certificate requests on macOS, iOS, iPadOS, Windows, and Android to only accept the one-time challenge Fleet sent to that host for that certificate. Certificates that were being delivered during the upgrade are retried automatically.
- Changed host identity certificate renewals to be signed over the new key. Set `auth.require_host_identity_renewal_key_binding` to reject renewals from older fleetd.
- Changed host identity certificate requests that use an enroll secret to fail if the host already has a valid certificate, unless that certificate was never used to enroll the host and the request is signed with the key it was issued for. Certificate renewal is unchanged, and a host whose certificate expired can still request a new one. An enrolled host that lost its certificate must be deleted in Fleet before it can request a new one.
- Changed Fleet to reject software packages with malformed metadata as invalid installers.
- Changed Fleet to reject software packages with oversized metadata.
- Restricted getting or downloading Fleet-managed profiles via the API.
- Redacted `$FLEET_SECRET` values in error responses.
- Reduced database load from listing a host's software (host details page, self-service, and `GET /hosts/:id/software`).
- Reduced database load from the per-server cron schedule check (runs on every schedule tick) by indexing `cron_stats` on stats type, instead of scanning every row for the schedule name to find triggered runs that don't exist.
- Improved efficiency of GitOps profile delete for many profiles and hosts.
- Improved performance of processing osquery result logs.
- Added jitter to shared ETag Redis cache TTLs (50-70 minutes instead of a fixed 60 minutes) to prevent synchronized cache expiry across all scope/platform records.
- Replaced the existing API router with Go's standard `http.ServeMux`. Minor HTTP behavior changes: `HEAD` requests to `GET` endpoints are now served, `405 Method Not Allowed` responses include an `Allow` header, and requests with unclean paths are redirected with `307` instead of `301`.
- Removed an unused database table that stored certificate authority settings before Fleet 4.74.
- Redesigned icons across the UI to Fleet's new icon set, including interface and action icons (chevrons, close, search, filter, edit, delete, download, install, and more), Fleet object and platform icons (user, policy, report, label, pin, GitOps, macOS, Windows, Linux, iOS, Android, and more), operating system logo tiles, and status icons (success, error, warning, info, pending, and more). Status icons are now outlined, except the filled error icon and the filled check that marks verified OS settings.
- Changed icons that rendered at 12px to 16px, updated icons so each one matches what it does (retry, update, automatic install, self-service, label filter, and sort), evened out icon spacing on the "More options" button and the critical policy badge, and used a thinner 12px external link icon next to small text and in tooltips.
- Updated the empty states on the host details Reports tab to match the empty states used in other lists.
- Lightened the critical and hidden badge icons on the Policies page to match the icons next to names on the Reports and Software pages.
- Changed Turn off MDM (Unenroll), Lock, Wipe, and Clear passcode in the host details **Actions** dropdown to stay visible but disabled, with a tooltip explaining why, while the host is locked, wiped, or has a pending MDM command.
- Updated the host details User card so hovering a multi-value field (Groups, Google Chrome profiles, Other emails) shows all values in a centered tooltip with an arrow.
- Updated the Location modal for unlocked iOS/iPadOS hosts to explain how to lock the host from **Actions > Lock**, and replaced the modal's Lock and Cancel buttons with a single Close button.
- Added uptime rendering in host vitals for ChromeOS hosts.
- Added a button to open the enrollment link in a new tab in the **Add hosts** modal for Android and macOS hosts.
- Split the "Only allow Apple Business enrollment" message in the Add hosts modal onto two lines.
- Simplified the "Allow only Apple Business enrollments" help text in **Settings > Organization settings > Advanced options**, and clarified that it only applies to Apple (macOS, iOS, iPadOS) hosts.
- Clarified that uploading an `.ipa` creates separate iOS and iPadOS titles that must be edited independently. The Add software page now shows a dedicated banner under the package info once an `.ipa` is selected, and the supporting tooltip on the file's iOS/iPadOS label has been removed.
- Changed the top "Edit" button on the software details page to "Edit appearance" for titles with multiple packages or versions.
- Removed the redundant "Play Store" label from the software details page for Google Play Store apps.
- Changed the configuration profile list to always show action buttons.
- Sorted fleets in the Transfer hosts modal alphabetically with "Unassigned" last, matching the fleet picker.
- Changed toast notifications to shrink to fit narrow viewports so the expand chevron and close buttons stay on-screen on a phone in portrait.
- Added an accessible name to the close button in modals, so screen readers announce it as "Close".
- Updated the MFA login, password reset, and change email confirmation emails to use the current green button design.
- Deprecated the setup experience script in favor of script-only software packages. The side navigation in the UI no longer shows it, but the direct URL is still accessible.
- Deprecated the `/fleet/hosts/{id}/configuration_profiles` endpoint. Use `/fleet/configuration_profiles` to list the configuration profiles on a fleet, or `mdm.profiles` in `/fleet/hosts/{id}` for a host's profiles.
- Improved consistency on some edge cases in RPM version comparisons.
- Updated Go to 1.27.4.
- Fixed the vulnerability exposure chart using gigabytes of Fleet server memory on instances with many hosts. A chart request that takes longer than 30 seconds now returns an error asking to narrow the filters instead of running until the request times out.
- Fixed Fleet running out of memory when listing software versions with a search or the vulnerable filter and no page size. `GET /api/v1/fleet/software/versions` now streams its response, which is returned as compact JSON instead of indented JSON.
- Fixed a crash when listing a host's software with a search or the vulnerable filter, for a host that reports thousands of long versions of the same software.
- Fixed host software listing a version against the wrong installed software when an earlier version of the same software contains a comma.
- Fixed an issue where more than about 64,000 hosts setting their disk encryption status at once would fail and block the cron job indefinitely.
- Fixed batch script runs not running in the background, which could cause a timeout with a large number of hosts.
- Fixed performance stats of deleted reports being left behind on large instances when their delete hit a lock wait timeout. They are now deleted in batches.
- Fixed the hourly report performance stats job processing stats left behind by deleted reports, which could make it run for about 30 minutes on large instances.
- Added an hourly cleanup of performance stats left behind by deleted reports.
- Fixed slow performance on the software library and add Fleet-maintained apps pages.
- Fixed Fleet answering `401 Authentication required` for a valid session or API token when the database could not be reached during authentication. The REST API, SCIM, and software and bootstrap package uploads now answer with a `500`, so API clients no longer mistake a database outage for an invalid token.
- Fixed a bug where deleting a report or losing connection while running `fleetctl report` or `fleetctl query` caused `fleetctl` to panic.
- Fixed a host being able to hide vulnerabilities on other hosts' RPM packages by reporting a different package epoch. The epoch is now part of an RPM package's identity, so hosts that report different epochs for the same package version get separate software versions.
- Fixed Windows 10 LTSC 2019, LTSB 2016, and Windows Server 2019 and 2016 hosts reporting no display version (for example `1809`), which caused Windows 10 LTSC/LTSB hosts to receive no operating system vulnerabilities.
- Fixed Ubuntu and RHEL hosts reporting vulnerabilities from OSV advisories that the vendor had withdrawn.
- Fixed false positive vulnerabilities (CVE-2024-12496, CVE-2024-13709) reported for the Linear desktop app on macOS, which was incorrectly matched to the "Linear" WordPress plugin CPE.
- Fixed false positive vulnerability CVE-2021-43635 reported for the OpenAI Codex CLI installed with Homebrew (`codex`), which was incorrectly matched to the CPE of the Codex notes app.
- Fixed false positive vulnerability CVE-2017-2744 reported for current HP Support Assistant 9.x versions on Windows.
- Fixed the OneDrive Photos add-on (listed as "Photos" in Windows programs) being matched to the Windows Photos app CPE, which caused false positive CVEs such as CVE-2022-30168.
- Fixed the host software list's vulnerable filter and CVE search returning titles for a host with no software inventory when other hosts had matching versions.
- Fixed an issue where server-internal list options (such as the Fleet Premium flag on `GET /api/v1/fleet/vulnerabilities`) could be set through a JSON body on GET requests, letting Fleet Free bypass Premium-only filters and sort keys.
- Fixed account-driven user enrollment (iOS/iPadOS) linking a host to an IdP account other than the one its enrollment certificate was issued for.
- Fixed quoting of the username in the macOS user configuration profiles query.
- Fixed GitOps re-applying unchanged policies holding up hosts' policy results and queued installs.
- Fixed GitOps policy applies failing with a deadlock while hosts run policy automation scripts.
- Fixed GitOps rejecting "Unassigned" in `volume_purchasing_program` fleets, which also removed the VPP token from "Unassigned" and deleted its App Store apps mid-run.
- Fixed a VPP token being assigned to "Unassigned" instead of the named fleet when `volume_purchasing_program` spelled the fleet name in a different Unicode form.
- Changed GitOps to reject "Unassigned" in `volume_purchasing_program` fleets while a fleet created before the name was reserved is still named "Unassigned", and to ask you to rename that fleet.
- Fixed GitOps software batches hanging when an installer download stalls.
- Fixed `fleetctl gitops --dry-run` reporting success for software that would fail on the real run (for example an unknown Fleet-maintained app slug or an invalid URL) when the fleet doesn't exist yet.
- Fixed `fleetctl gitops --dry-run` reporting success for scripts that would fail on the real run (for example an unsupported interpreter or a duplicate file name) when the fleet doesn't exist yet.
- Fixed GitOps dry runs not checking if Android apps are unavailable.
- Fixed a bug where a Fleet-maintained app could be swapped in GitOps when it shares a software title with an already added app, which sometimes produced an unclear error message.
- Fixed a bug where duplicate in-house apps could be added via GitOps.
- Fixed `fleetctl generate-gitops` writing two fleets to the same file when one name had `/ \ : * ? " < > |` where the other had a letter (for example, `Mac/Win` and `Macawin`), which made applying the export with `--delete-other-fleets` delete one of them. Each fleet now gets its own file, no fleet takes Unassigned's `unassigned.yml` or the `no-team.yml` that `fleetctl gitops` rejects, and `--fleet` exports the fleet with that name, in any case.
- Fixed the GitOps GitLab CI template so overlapping applies (push and scheduled pipelines) run one at a time via a `resource_group`, matching the GitHub workflow's `concurrency` group.
- Fixed batch profile uploads (GitOps) not recognizing Apple OS update declarations and Windows OS update profiles written with escaped characters, which skipped the OS update checks.
- Fixed an issue where an Apple declaration could be uploaded with an empty name.
- Fixed an issue where Fleet would not return an error when Apple MDM is off and only declarations are sent through the batch profile API.
- Fixed Windows MDM commands that Fleet can't deliver, for example because they reference a custom variable that no longer exists, staying pending forever. They're now marked as failed with the reason, and a configuration profile behind one is retried and then marked as failed. A custom command that references a missing custom variable also no longer holds back the host's other MDM commands.
- Fixed a bug where a failed APNs push during App Store or in-house app install verification made Fleet send a growing number of duplicate verification commands to the host.
- Fixed an issue where Fleet cleared the macOS bootstrap token on re-enrollment even though a new one isn't guaranteed to be escrowed. Fleet now keeps it on enrollment and replaces it only when a new `SetBootstrapToken` command comes in.
- Fixed Android hosts accepting a WIPE through `POST /api/v1/fleet/commands/run`, or a Clear passcode request, while a wipe from the host's Wipe or Unenroll action was still pending. A `/commands/run` WIPE is now also refused while a Lock is pending or after the host was wiped, matching the wipe endpoint.
- Fixed the host details page showing a Windows disk encryption status of "Enforcing" for a host that is not enrolled in Fleet MDM, which disagreed with the disk encryption host counts.
- Fixed an issue where the profile assignment part of the MDM status modal would flash for hosts not in Apple Business.
- Fixed an issue where the license overuse banner counted pending hosts.
- Fixed the Update package endpoint allowing a pinned version to be set that does not match any existing installer.
- Fixed Fleet-maintained apps not updating scripts when the version is pinned.
- Fixed Fleet-maintained app patch policies continuing to use an outdated query after Fleet changed the app's patch query without publishing a new app version. Out-of-date patch policies are now corrected by the hourly Fleet-maintained app auto-update job, and their results are cleared so hosts report again against the corrected query.
- Fixed a failed software installer upload leaving a truncated installer in the local filesystem store (deployments without S3). Uploading the same package after a failed upload now stores the whole file instead of keeping the truncated one.
- Fixed patch notifications keeping the old fleet's apps after a host moves to another fleet, which could install the old fleet's package on the host at the deadline and stopped the new fleet's patch from joining the notification.
- Fixed policy install and script automation retries not checking if the host is still in the policy's scope.
- Fixed the OpenVPN Connect Windows Fleet-maintained app never being detected as installed (and its patch policy always passing). The app's name in the installed programs list is exactly "OpenVPN Connect", but the detection queries required a trailing space after the name.
- Fixed Windows Fleet-maintained app detection and patch policy queries for DevToys and gPodder when their registered display names include additional text.
- Fixed the Krita (Windows) Fleet-maintained app's `exists` and `patched` queries so they match the installed app and the patch policy fails on hosts running an older version.
- Fixed detection and patch policy queries for the grepWin Fleet-maintained app on Windows to match the MSI display name.
- Fixed some Fleet-maintained apps showing up in separate rows per platform on the Add software page.
- Fixed search on the **Add software > Fleet-maintained** page matching the platform suffix (for example "for Windows") of apps that show without it, like "R" and "WeChat". Apps whose name always includes the suffix (for example "Google Credential Provider for Windows") still match.
- Fixed the software details page for Android web apps: the type now shows as "Web app (Android)", the Versions count and **Add version** button are hidden, the library row shows the app's icon and name, and the **Edit targets** modal (previously **Edit version**) edits only targets, without the Name and Configuration fields.
- Fixed add and edit software showing a generic "Couldn't add. Please try again." instead of the friendly timeout message when Fleet is behind Cloudflare and the request hits Cloudflare's 524 origin timeout.
- Fixed **Add software > App Store** showing "VPP isn't enabled" to a fleet admin whose fleet isn't added to a VPP token. The page now shows the "ask your admin to add this fleet to VPP" empty state in that case.
- Fixed a bug where the global activity feed showed 0 hosts for a canceled batch script run.
- Fixed a bug where hosts that reported script results after a batch script run was canceled did not count as canceled.
- Fixed editing a saved script skipping the file type checks that Add script applies: an edit now returns the same validation errors as Add script for that script's file type (for example, a `.py` script without a python shebang or a `.ps1` script starting with a shebang).
- Fixed the script batch details page spinning forever when the batch no longer exists. It now shows an error.
- Fixed `PATCH /api/v1/fleet/global/policies/:id` with `script_id` and `POST /api/v1/fleet/spec/policies` with `software_title_id` on an "All fleets" policy returning a 500 error. Fleet now returns a 400 error with a clear message.
- Fixed the Apple MDM, host identity, and conditional access SCEP `PKIOperation` endpoints returning a 500 instead of a 400 when the request body is not a valid SCEP message (for example, arbitrary bytes or too deeply nested BER).
- Fixed API path parameters containing an encoded `/` (`%2F`) or `%` (`%25`), such as names with slashes, returning 404 or being decoded twice.
- Fixed SCIM requests not being traced when `logging.tracing_enabled` is on and `logging.tracing_type` is unset.
- Fixed a bug where the `deleted_app_store_app` activity dropped the `software_display_name` field when no display name override was set. It now always emits the key (empty string when no override), matching the other software activities.
- Fixed the "created a policy" activity for install policies Fleet creates when software is added with automatic install. The activity feed and activities API now include the fleet.
- Fixed a bug where editing an App Store app version through the API with only some fields logged an activity without the version's labels or configuration.
- Fixed adding, changing, and removing users in **Settings > Fleets > Users** not appearing in the activity feed.
- Fixed the dashboard Activity card hiding its heading and Manage automations button when you return to the dashboard from another page within a few seconds.
- Fixed the dashboard activity feed showing "Fleet" before "Wipe failed on <host>."
- Fixed the Hosts online chart counting a host as online in two cells for viewers in time zones with a 30- or 45-minute offset (for example India, Iran, Nepal, and Newfoundland).
- Fixed host details showing "Last fetched almost 27 years ago" for hosts that haven't been fetched yet. The header now shows the last MDM check-in until the first fetch.
- Fixed host memory showing "-0.0 GB" when osquery cannot report it (for example on some Hyper-V VMs). It now shows "---".
- Fixed host details showing a loading spinner forever for a URL whose host ID is not a number or is 0. The page now shows the 404 page.
- Fixed the missing space before the setting name in the "can't enroll in Apple MDM" banner on the Host details page.
- Fixed a bug where the install details modal's timestamp didn't match the activity's timestamp.
- Added the missing space before "rolling" in the title of a rolling Arch Linux, Manjaro, or CachyOS operating system's details page.
- Fixed the agent options editor so that whitespace-only agent options are saved as empty agent options instead of an empty request body.
- Fixed the Script editor (**Controls > Scripts**) and YAML editor (**Software > Android app configuration**, agent options, custom profile) so the red error border shows when the field has an error, matching the SQL editor and text inputs.
- Fixed long script names in the scripts library being cut off mid-word without an ellipsis or full-name tooltip.
- Fixed a long fleet name with no spaces running past its column and scrolling the edit and new policy pages sideways.
- Fixed deleting a fleet sending a second request while the first was still in progress, which could show both success and error toasts.
- Fixed the fleet rename form, which showed a generic error instead of the reserved name error when the new name was "All fleets", "Unassigned", or the old "All teams" or "No team" in a different case.
- Fixed the password reset page, which showed an error instead of the no access page for a user with no global or fleet role.
- Fixed the "Add users" modal on a fleet's Users page not closing when Escape is pressed while the user search field is focused.
- Fixed Android configuration profile validation errors to say "Couldn't edit." instead of "Couldn't add." when editing a profile.
- Fixed the My account page's account details and Change password forms to validate on blur, clear errors on focus, surface every inline error when the submit button is clicked, and use the standard error copy ("Enter your name" rather than "Full name field must be completed", "Match the password above" rather than "New password confirmation does not match new password").
- Fixed the Change password form so a too-short new password is flagged even when other fields are empty.
- Fixed the user form showing the browser's validation bubble instead of Fleet's inline error for an email without "@".
- Fixed the placement of tooltips on disabled controls on the setup experience **Users** page, and stopped showing the GitOps mode tooltip when MDM is off.
- Fixed the DPC extras box on the Android zero-touch page growing and shrinking each time you pick a different fleet.

## Ready to upgrade?

Visit our [Upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs to update to Fleet 5.0.0.

<meta name="category" value="releases">
<meta name="authorFullName" value="Luke Heath">
<meta name="authorGitHubUsername" value="lukeheath">
<meta name="publishedOn" value="2026-12-08">
<meta name="articleTitle" value="Fleet 5.0.0 | Fleet's AI skill, AI-native configuration profile builder, AI governance, and more...">
<meta name="articleImageUrl" value="../website/assets/images/articles/fleet-5.0.0-1600x900@2x.png">
