# See what AI coding agents did on a host

AI coding agents run commands and change files on your users' computers. When you investigate suspicious activity, you need to know what an agent did and whose account it used. This guide shows you how to review a host's AI sessions in Fleet, and how to limit what Fleet collects or turn it off.

## Prerequisites

- Fleet 5.0.0 or later, with Fleet Premium.
- macOS, Windows, or Linux hosts running Fleet's agent (fleetd) 1.64.0 or later.
- To see AI sessions: the admin or maintainer role, either globally or for the host's fleet.
- To limit or turn off collection: the global admin role, a GitOps repository, or access to your Fleet server's configuration.

## What Fleet collects

Fleet collects AI sessions by default. It supports Claude Code, GitHub Copilot CLI, Cursor, Codex CLI, and Gemini CLI.

| Data | Collected automatically |
|---|---|
| Agent, version, model, start and end times, and token counts | Yes |
| Local user, and the account the agent is signed in with | Yes |
| Project path, Git repository, and branch | Yes |
| Tool calls, such as commands run and files read or written, with their arguments | Yes |
| Number of prompts and responses | Yes |
| Text of prompts and responses | No |
| Output of commands and other tools | No |

Arguments can include secrets, such as a password in a command. They can also include the content an agent wrote to a file. Fleet cuts arguments larger than 8 KB.

Hosts report the sessions active in the last 7 days. Fleet keeps each session for 30 days after it was last active, even if the user deletes it from the host.

> **Warning:** Anyone who can run any live report can read the text of prompts, responses, and command output from the `ai_agent_session_messages` table. This includes technicians and Observer+ users, who can't see AI sessions on the **Host details** page. To prevent this, [disable the table](https://fleetdm.com/guides/disable-osquery-tables). Fleet then can't collect tool calls either, so also [set the maximum number of tool calls to 0](#keep-sessions-without-commands).

## Review a host's AI sessions

1. Go to **Hosts** and select a host.
2. Find the **AI sessions** card. It lists sessions from the last 30 days, with the most recently active first.
3. Check **User account** to see which account the agent was signed in with. If the agent didn't record an account, this is the local user.
4. Select a session to see its model and events. Each event is one tool call, such as a command or a file edit.
5. Select an event to see the tool's name and arguments.

> **Note:** The account comes from the agent's own configuration files, which the user can edit. Treat it as a lead, not as proof of identity.

To search sessions by user, project, repository, or model, use the API to [list the host's AI sessions](https://fleetdm.com/docs/rest-api/rest-api#list-hosts-ai-sessions). The API also returns details that the Fleet UI doesn't show, such as token counts and whether each tool call was allowed, denied, or failed.

## Turn off collection

This stops Fleet from collecting AI sessions from all hosts. You can't turn it off for a single fleet. Sessions that Fleet already collected stay until 30 days after they were last active.

> **Note:** Turning off [AI features](https://fleetdm.com/guides/ai-in-fleet#turn-off-ai-features) doesn't stop Fleet from collecting AI sessions. They're separate settings.

### In the Fleet UI

1. Go to **Settings > Organization settings > Advanced options**.
2. Uncheck **Store host AI sessions**.
3. Select **Save**.

### With GitOps

In `default.yml`, set `ai_sessions_disabled` to `true` under `server_settings`:

```yaml
org_settings:
  server_settings:
    ai_sessions_disabled: true
    # ...your existing settings
```

Then run `fleetctl gitops` or merge the change in your GitOps repository.

> **Warning:** If you use GitOps, always set this option in `default.yml`. If you leave it out, the next GitOps run turns collection back on, even if you turned it off in the Fleet UI.

## Keep sessions without commands

To see which agents people use without storing commands, file paths, or other arguments, set the maximum number of tool calls to 0 in your [Fleet server configuration](https://fleetdm.com/docs/configuration/fleet-server-configuration#osquery-ai-session-max-tool-calls):

```yaml
osquery:
  ai_session_max_tool_calls: 0
```

If you use environment variables, set `FLEET_OSQUERY_AI_SESSION_MAX_TOOL_CALLS=0`. Restart your Fleet server to apply the change.

Fleet still collects sessions, including each session's project path. Tool calls that Fleet already stored stay until their session expires.

## Troubleshoot

**A session has no events**

Fleet collects a session's events on the refresh after it collects the session. Hosts refresh every hour by default. To speed this up, select **Refetch** on the **Host details** page, wait for it to finish, then select it again. If there are still no events, check whether your server's maximum number of tool calls is set to 0. Fleet also can't collect events if the session was already deleted from the host.

**A session is missing**

Fleet doesn't find sessions in these cases:

- The session ran in Windows Subsystem for Linux (WSL). Support is [requested](https://github.com/fleetdm/fleet/issues/61458).
- The agent stores its files outside the default folder, for example because `CLAUDE_CONFIG_DIR` or `CODEX_HOME` is set.
- The session was last active more than 7 days before the host first reported AI sessions.

**A long session is missing its latest events**

Fleet stores the first 10,000 tool calls of each session by default. To store more, raise [`osquery_ai_session_max_tool_calls`](https://fleetdm.com/docs/configuration/fleet-server-configuration#osquery-ai-session-max-tool-calls).

**Codex CLI events only say "exec"**

This is a [known bug](https://github.com/fleetdm/fleet/issues/60591) with recent versions of Codex CLI. Select the event to see its arguments. The API can also report failed Codex CLI commands as allowed.

**A denied Gemini CLI command doesn't appear**

This is a [known bug](https://github.com/fleetdm/fleet/issues/60754). Don't rely on Fleet to show commands that a user denied in Gemini CLI.

## Further reading

- [Disable specific tables on your hosts](https://fleetdm.com/guides/disable-osquery-tables)
- [AI tools in software inventory](https://fleetdm.com/guides/software-inventory-reference#ai-tools)
- [Role-based access](https://fleetdm.com/guides/role-based-access)
- [What Fleet can see on your device](https://fleetdm.com/better)

<meta name="articleTitle" value="See what AI coding agents did on a host">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-12-30">
<meta name="description" value="Review the commands AI coding agents ran and the files they touched on a host, and limit or turn off what Fleet collects.">
