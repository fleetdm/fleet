# Disable specific tables on your hosts

Some osquery and fleetd tables can read data your privacy or legal team doesn't want collected. The `ai_agent_session_messages` table returns the full conversation from AI coding agents, `file_contents` and `file_lines` read any file on disk, `file` lists file paths and metadata, and `carves` uploads whole files to Fleet. This guide shows you how to turn these tables off on your hosts so no report, policy, or live report can query them.

## Prerequisites

- Fleet's agent (fleetd) on your hosts. Fleet applies these settings through fleetd, so hosts running plain osquery need the flags set locally.
- Admin access in Fleet, or a GitOps repository that manages your agent options.

## How it works

The osquery `disable_tables` flag takes a comma-separated list of table names. A disabled table doesn't exist on the host: any query that uses it fails with `no such table`. This works for built-in osquery tables and for tables that fleetd adds, like `ai_agent_session_messages`, `file_contents`, and `file_lines`.

File carving needs two more flags. Because fleetd turns carving on by default, set `disable_carver` and `carver_disable_function` to `true` to stop it, including the `carve()` SQL function.

All three are command-line flags, so they go under `command_line_flags` in your agent options, not `options`.

> **Warning:** If your agent options don't have a `command_line_flags` key yet, adding one replaces the osquery flags your hosts got from the fleetd installer. Add any flags you passed to `fleetctl package` (for example, `--osquery-flagfile`) to `command_line_flags` too.

## Disable the tables

Add these flags to `command_line_flags`. If you already have a `command_line_flags` section, add them to it.

```yaml
command_line_flags:
  disable_tables: ai_agent_session_messages,file,file_contents,file_lines,carves
  disable_carver: true
  carver_disable_function: true
```

Separate table names with commas and no spaces. To also stop session metadata (agent, user, project, and token counts), add `ai_agent_sessions` to the list.

> **Warning:** Several Fleet features read the `file` table. Disabling it stops Fleet from collecting each host's timezone on macOS and Linux, last opened times for DEB and RPM packages, and software installed to `Program Files` on Windows without a registry entry. It also breaks any of your own reports and policies that use it. If you need those features, leave `file` out of the list.

### In the Fleet UI

1. Go to **Settings > Organization settings > Agent options**.
2. Add the flags under `command_line_flags`.
3. Select **Save**.
4. Repeat for each fleet in **Settings > Fleets** > select a fleet > **Agent options**.

> **Note:** Hosts in a fleet use that fleet's agent options, not the ones in **Organization settings**. Add the flags to every fleet that should have these tables turned off.

### With GitOps

Add the flags under `agent_options` in `default.yml` for hosts in "Unassigned", and in each file in `fleets/` for hosts in a fleet:

```yaml
agent_options:
  config:
    # ...your existing options
  command_line_flags:
    disable_tables: ai_agent_session_messages,file,file_contents,file_lines,carves
    disable_carver: true
    carver_disable_function: true
```

Then run `fleetctl gitops` or merge the change in your GitOps repository.

> **Note:** Platform `overrides` in agent options don't support `command_line_flags`, so these flags apply to every platform in the fleet. That's fine, because osquery ignores a disabled table that doesn't exist on a host's platform.

Each host picks up the new flags the next time fleetd checks in with Fleet, and fleetd restarts with them. You don't need to restart hosts.

## Stop collecting AI sessions in Fleet

If you disabled `ai_agent_session_messages` for privacy reasons, you may also want Fleet to stop collecting AI sessions from hosts. Fleet Premium collects session metadata from `ai_agent_sessions` and each session's tool calls from `ai_agent_session_messages`.

To stop all collection, set `ai_sessions_disabled` to `true` under `server_settings` in `default.yml`. Fleet keeps sessions it already collected until 30 days after they were last active. See [server settings](https://fleetdm.com/docs/configuration/yaml-files#server-settings).

To keep sessions but stop collecting tool calls (and the commands they contain), set the server's [`osquery_ai_session_max_tool_calls`](https://fleetdm.com/docs/configuration/fleet-server-configuration#osquery-ai-session-max-tool-calls) to `0`.

## Verify

1. Go to **Hosts** and select a host.
2. Select **Actions > Live report**.
3. Run this query:

   ```sql
   SELECT name, value FROM osquery_flags WHERE name IN ('disable_tables', 'disable_carver', 'carver_disable_function');
   ```

   `disable_tables` lists your tables, and both carver flags are `true`.

4. Run a query against a disabled table, like `SELECT * FROM file_lines WHERE path = '/etc/hosts';`. The host returns a `no such table: file_lines` error.

> **Note:** `osquery_registry` still lists disabled tables with `active` set to `1`. Don't use it to check whether a table is disabled.

## Troubleshoot

**Flags don't show up on the host**

Check that the flags are under `command_line_flags` and not `options`, and that you added them to the host's fleet. Hosts that enrolled with an enroll secret you've since revoked don't get new flags. Re-enroll those hosts with a current enroll secret.

**Hosts report errors for Fleet's AI session tool calls**

Fleet keeps asking hosts for tool calls after you disable `ai_agent_session_messages`, and those requests fail with `no such table`. Set `ai_sessions_disabled` to `true` or `osquery_ai_session_max_tool_calls` to `0`, as described in [Stop collecting AI sessions in Fleet](#stop-collecting-ai-sessions-in-fleet).

## Further reading

- [Agent configuration: options and command_line_flags](https://fleetdm.com/docs/configuration/agent-configuration#options-and-command-line-flags)
- [File carving](https://fleetdm.com/guides/file-carving)
- [osquery flags reference](https://osquery.readthedocs.io/en/stable/installation/cli-flags/)

<meta name="articleTitle" value="Disable specific tables on your hosts">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-12-08">
<meta name="description" value="Turn off osquery and fleetd tables like file_contents, carves, and ai_agent_session_messages with the disable_tables flag.">
