---
name: fleet-extension
description: Build, test, and contribute custom osquery tables and extensions for Fleet. Use whenever someone wants data osquery or fleetd doesn't report yet, even if they never say "extension" ("I need a table that shows…", "can Fleet report on…", "turn this command's output into something I can query"), and whenever a task touches orbit/pkg/table, a .ext binary, extensions.load, osquery-go, fleetd_tables, or a new schema/tables/*.yml file. Covers checking whether the data or the name already exists, writing Go code that's safe as root/SYSTEM, testing against real osquery, deploying a standalone extension ("my extension won't load", "no such table"), porting it into fleetd, and the story, draft pull request, and CodeRabbit review that get it merged.
compatibility: Needs a checkout of the Fleet repo, a bash shell, git, Go, and network access. Docker is optional (tests as root on Linux), and so is the gh CLI (filing the story and pull request).
---

# Fleet extensions and fleetd tables

An osquery extension is a separate program that adds tables to osquery. fleetd (Fleet's agent, in `orbit/`) is one too: it ships about 100 extra tables. So a table can live in two places, and the same Go package works in both:

| | Standalone extension | fleetd table |
|---|---|---|
| Lives in | Your own repo, one `.ext` per platform | `orbit/pkg/table/<name>/` in this repo |
| Reaches hosts | You install it and keep it updated | Every host, with the next fleetd release |
| Choose it when | You need it this week, or it's specific to your company | Other Fleet users would want it. This is what a contribution means |

## Where to start

| Task | Read |
|---|---|
| Add a table to Fleet | The workflow below, then [contributing.md](references/contributing.md) at step 5 |
| Build something to deploy yourself | Steps 1–4, then [deploying.md](references/deploying.md) |
| Write or review table code | [table-code.md](references/table-code.md) |
| It won't load, `no such table`, no rows | [deploying.md#troubleshooting](references/deploying.md#troubleshooting) |
| Write the story, PR, or review replies | [contributing.md](references/contributing.md) |

Read a reference when you reach the step that needs it, not all of them up front. Run every command here from the root of the repo.

## Workflow

### 1. Check that it doesn't exist

```bash
bash .claude/skills/fleet-extension/scripts/check_name.sh <table_name>
```

It searches this repo, osquery's `master` (which includes tables that aren't released yet), and open osquery pull requests, and lists tables with similar names. Look at the similar ones: the data is often already there under another name. Also consider whether existing tables can do the job without new code: `file`, `plist`, `registry`, `file_lines`, `parse_json`, or [automatic table construction](https://osquery.readthedocs.io/en/stable/deployment/configuration/#automatic-table-construction) for a SQLite file. If they can, say so and give the query, because that's faster for everyone. The query itself is worth contributing, in `docs/queries.yml`.

Two tables can't share a name. fleetd had to rename `sshd_config` to `fleetd_sshd_config`, a breaking change, because osquery later added its own. If the name is generic enough that osquery might want it, prefix it with `fleetd_`.

### 2. Settle the design

Write these down before the code. They become the schema, the story, and the test plan:

- **What one row is**, and what makes it unique.
- **Columns**: name, type, and what each means when it's empty. Use `BIGINT` for sizes, IDs, and timestamps: osquery wraps a value over 2^31 in an `INTEGER` column without an error.
- **The query people will run**, and the policy, if there is one.
- **No data vs. can't tell.** Not installed → no rows. Installed but unreadable → an error. A policy like `SELECT 1 WHERE NOT EXISTS (...)` passes on zero rows, so a swallowed error reports a broken host as compliant. When there's one row per user or file, put the reason in an `error` column instead, so one person's broken file can't hide everyone else's, and have the policy check it.
- **Platforms**, and whether it needs Full Disk Access on macOS.
- **The smallest version that answers the question.** Reviewers read every line, so more columns, file formats, and edge cases mean a slower merge. Build what was asked, write down what it doesn't cover, and leave the rest for a second pull request.
- **What it exposes.** Results go to the Fleet server and its logs, so leave out secrets, and call out anything personal in the story.

### 3. Write it

Write it in Go, the only language Fleet supports: fleetd compiles its tables in. If you're starting from an existing script, port its logic instead of calling it. Avoid cgo unless you need a macOS framework, because then it only builds on a Mac.

```bash
bash .claude/skills/fleet-extension/scripts/scaffold.sh <table_name> fleetd        # in this repo
bash .claude/skills/fleet-extension/scripts/scaffold.sh <table_name> ~/src/<name>  # standalone
```

The template is a working table with tests: it runs a command by absolute path with a deadline, an output cap, and a fixed environment, and separates "not installed" from "failed". Replace the `df` example with your source and delete what you don't need (a table that reads a file doesn't need `runTool`).

Your code runs **as root or SYSTEM, on every host, whenever someone runs a query**, and osquery doesn't limit an extension's memory or CPU. The rules that follow from that:

1. **Absolute paths to binaries.** Never `$PATH`, `which`, or a shell. Pass arguments as a list, with `--` before any value that came from the query.
2. **Don't run something a user can replace.** `/usr/bin/x` is fine. `/opt/homebrew/bin/x` and anything in a home directory belongs to a user, so running it as root gives that user root. Run it as its owner, or don't run it.
3. **Treat files in home directories as hostile.** They can be symlinks to `/etc/shadow`, FIFOs that never return, or 50 GB.
4. **Cover every user.** Root's home directory and environment aren't the user's. Loop over all home directories.
5. **Bound everything**: time, output, file size, rows, directory depth.
6. **Return errors, don't log and continue.** See step 2.
7. **Expect repeated calls.** A join calls your table once per outer row, and `IN (a, b)` calls it once per value.

[table-code.md](references/table-code.md) has the code for each, the helpers fleetd already has, and how osquery passes constraints. Read it before you write anything that opens a user's file, runs a third-party binary, or handles a `WHERE` value.

### 4. Test against real osquery

Unit tests alone miss the common failures: name conflicts, wrong column types, missing flags, permissions.

```bash
go build -o /tmp/fleetd_tables.ext ./orbit/cmd/fleetd_tables   # or your standalone .ext
bash .claude/skills/fleet-extension/scripts/query.sh /tmp/fleetd_tables.ext "SELECT * FROM <table_name>"
```

`query.sh` starts a throwaway osquery without root, and leaves the installed agent alone. Root is how it runs for real, and the results often differ, so test that too:

- **macOS**: the same command with `sudo`.
- **Linux**, from any computer with Docker: `scripts/query_linux.sh <linux .ext> "<SQL>" [setup.sh]` runs it as root in a container with osquery. `setup.sh` prepares the host: more users, a FIFO, a link to `/etc/shadow`, a stand-in for a tool.

[testing.md](references/testing.md) has the full QA list, including the cases reviewers ask about.

Write down what you ran, on which OS, and what came back. The pull request needs it, and what wasn't tested has to be stated there too.

### 5. Contribute it

Follow [contributing.md](references/contributing.md). In short:

1. **Story.** File a feature request with the problem, the current workaround, and an example query. Product decides on names and columns, so it's cheaper to agree before the review.
2. **Code**: the package, its registration in `extension_<platform>.go`, and tests.
3. **Docs**: `schema/tables/<name>.yml`, then `go run .claude/skills/fleet-extension/scripts/sync_schema.go <name>` to copy it into the JSON.
4. **Changes file** in `orbit/changes/`, not `changes/`.
5. **Draft pull request** that starts from `.github/pull_request_template.md`.
6. **CodeRabbit**: comment `@coderabbitai review` (it skips drafts), and fix or answer every finding.
7. **A person** marks it ready, and a Fleet engineer reviews and merges it. That's the finish line.

## If you're an AI agent

These apply whichever agent or harness you run in:

- For a fleetd table, also read `AGENTS.md` and `.claude/rules/fleet-orbit.md`. Some agents load them by themselves, and others don't.
- If your harness sandboxes commands, a script can fail because of the sandbox and not the code. `check_name.sh` and the first Go build need the network, `query.sh` opens a local socket, and `query_linux.sh` needs Docker. Ask for permission to run it outside the sandbox. Don't skip the test or report it as passed.
- Filing an issue, pushing, opening a pull request, and commenting are public. Show the person the text and get their OK first.
- Open pull requests as drafts. Never mark one ready, approve it, or merge it.
- Check a QA box only for something you ran and saw work. "Not tested on Windows" is a fine thing to write in a pull request. A checked box for a test nobody ran isn't.
- Don't install extensions into the person's running agent or restart orbit without asking. `query.sh` covers most testing without either.
