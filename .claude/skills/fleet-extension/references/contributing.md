# Getting a table into Fleet

- [1. The story](#1-the-story)
- [2. The code](#2-the-code)
- [3. The schema](#3-the-schema)
- [4. The changes file](#4-the-changes-file)
- [5. The draft pull request](#5-the-draft-pull-request)
- [6. CodeRabbit](#6-coderabbit)
- [7. Review and merge](#7-review-and-merge)

Good examples to copy: [apple_accounts](https://github.com/fleetdm/fleet/pull/55403) (reads user files), [sshd_config](https://github.com/fleetdm/fleet/pull/56554) (runs a command), and [its rename](https://github.com/fleetdm/fleet/pull/60719) (a breaking change).

## 1. The story

A new table is a product change, so a Product Designer decides whether Fleet wants it, and what it's called. File the issue before the pull request, or a name or column change will cost you a round of review. If a query over existing tables gets the same data, contribute the query instead, in `docs/queries.yml` (Fleet's public query library) or as an example in the table's YAML file. It's a small change, and people can use it right away.

Fleet reviews every line whoever, or whatever, wrote it, so review time is the slow part ([community contributions](https://fleetdm.com/handbook/engineering#community-contributions)). Keep the pull request to one table, and understand all of it before you ask someone else to.

**Outside Fleet**, use the [feature request template](https://github.com/fleetdm/fleet/issues/new?template=feature-request.md). Fleet turns it into a story. **At Fleet**, use the [story template](https://github.com/fleetdm/fleet/issues/new?template=story.md).

Search the open and closed issues first. Then answer, in this order:

```markdown
**Title:** Add a `<name>` table to fleetd that reports <what>

## Problem
Who needs this, and what they can't answer today. One real situation is better than a list.

## Current workaround
What people do now (a script, ATC, nothing), and why it isn't enough.
Name the existing tables you checked, and what they're missing.

## Ideal workflow
As a(n) <role>, I want to <query> so that I can <decision or action>.

    SELECT … FROM <name> WHERE …;

## Proposed table
Platforms, what one row is, and when there are no rows compared with an error.

| Column | Type | Description |
|---|---|---|

## Things to know
Permissions it needs (Full Disk Access), personal data it exposes, cost, and the
risk of the source changing.
```

In the story template, the table goes under "Fleet's agent (fleetd) and Fleet Desktop changes", and most other lines are "No changes". Write a **test plan** QA can follow without knowing the code:

- **Core flow**: how to set up a host that has data, the query, and the exact rows to expect.
- **Edge cases**: not installed, no permission, two users, nobody logged in, and each platform where the table shouldn't exist.

## 2. The code

1. The package goes in `orbit/pkg/table/<name>/`.
2. Register it in `PlatformTables` in `orbit/pkg/table/extension_darwin.go`, `extension_linux.go`, or `extension_windows.go`. If it supports every platform, use `OrbitDefaultTables` in `extension.go`:

   ```go
   table.NewPlugin(<name>.TableName, <name>.Columns(), macadminsutils.RecoverPanics(<name>.TableName, <name>.Generate)),
   ```

   A panic in a fleetd table takes orbit down, and orbit is what installs the fix. Import `macadminsutils "github.com/macadmins/osquery-extension/pkg/utils"` where it isn't already.
3. Don't add work to orbit's startup. Anything that can crash before orbit's update check can't be fixed remotely.
4. Avoid new dependencies. Each one ships to every host, and needs its own review.

**If you're porting a standalone extension**, replace `log.Printf` with zerolog, use the [helpers in fleetd](table-code.md#helpers-in-fleetd), and plan for hosts that have both. fleetd skips its own table if the name is taken, but if fleetd registers first, osquery rejects the *whole* standalone extension. Tell people to remove the extension or ATC entry first, in the schema notes and the changes file.

## 3. The schema

`schema/tables/<name>.yml` becomes the page at fleetdm.com/tables, and the autocomplete in Fleet's query editor:

```yaml
name: <name>
platforms:
  - darwin # also: linux, windows
description: What one row is, and when there's no row.
columns:
  - name: uid
    description: UID of the local user. Join to the `users` table on this column.
    type: bigint # the same type as in Columns()
    required: false # true only for table.RequiredColumn()
notes: |-
  - This table is not a core osquery table. It is included as part of Fleet's agent ([fleetd](https://fleetdm.com/docs/get-started/anatomy#fleetd)).
  - Permissions it needs, when the query fails, and what the data can't tell you.
evented: false
examples: |-
  What this query is for.

  ```
  SELECT username, version FROM <name> JOIN users USING (uid);
  ```
```

Then copy it into the JSON that Fleet's UI uses. CI regenerates that file and fails if yours differs:

```bash
go run .claude/skills/fleet-extension/scripts/sync_schema.go <name>
git diff --stat schema/    # should be only your .yml and one block in the .json
```

Run it again after every edit to the YAML file. Before you move on, run every example, and check that names, types, and "empty when" match the code. Reviewers compare them.

## 4. The changes file

One line in `orbit/changes/<issue number>-<short-name>`. fleetd has its own release notes, so `changes/` is the wrong folder, and a common mistake.

```
- Added the `<name>` table to fleetd on macOS and Linux, which reports <what>.
```

Add a line if people have to do something, like remove an extension with the same name.

## 5. The draft pull request

Work on a branch in your fork. Before you open it:

```bash
gofmt -l orbit/pkg/table/<name>                    # prints nothing
go vet ./orbit/pkg/table/... && go test -race ./orbit/pkg/table/<name>/...
make lint-go-incremental
git diff --stat origin/main                        # only files you meant to change
```

Title: ``Add `<name>` table to fleetd``. The description has to start from `.github/pull_request_template.md`, or a CI check fails. Copy the file, then:

- Set **Related issue** to `Resolves #<number>`.
- Add a short **Summary** above the checklist: what the table reports, a query with its real output (change names and emails), and choices a reviewer would question. For example: runs as the file's owner, fails without Full Disk Access.
- Add **How I tested it**: your notes from [testing.md](testing.md#record-it), and what you didn't test.
- Delete the sections that don't apply (Frontend, Database migrations, Apple MDM commands, New Fleet configuration settings). Keep **Testing** and **fleetd/orbit/Fleet Desktop**.
- Check only what's true. Leave "Verified that fleetd runs on macOS, Linux and Windows" and the auto-update line unchecked if you only used the harness, and say so.
- If AI wrote any of it, add this between Testing and the next section, with the exact model ID or `unknown`:

  ```markdown
  ## AI

  **AI:** <tool> (<model ID>)
  ```

```bash
gh pr create --draft --title "Add \`<name>\` table to fleetd" --body-file <file>
```

## 6. CodeRabbit

It doesn't review drafts by itself. Comment `@coderabbitai review`, and again after you push fixes. It limits reviews per hour, so push fixes together. Other bots may comment as well, and the same applies to them.

For each comment, check whether it's right before you do anything:

- **Right**: fix it, add a test that fails without the fix, and reply with the commit.
- **Wrong**: reply with the reason, and evidence where you have it ("osquery filters rows again, so a missed constraint is slow but not wrong").
- **Right, but separate**: say so, and file an issue.

Then resolve the thread. Don't leave one unanswered, and don't change correct code to make a bot happy. After a fix, look for the same mistake in the rest of the table.

What reviewers have flagged on earlier tables, so you can check first:

- An error that's logged or skipped, so rows are missing and nobody knows
- Binaries found through `$PATH`, or in folders users can write to
- No timeout, or no limit on output, rows, or file size
- A check on a path and then a separate open, which leaves a gap to swap the file
- Query input or file contents in an error message
- Constraints used without looking at the operator
- An example like `status != 'ok'` that also matches empty values
- YAML that doesn't match the code, or JSON that doesn't match the YAML
- Changes file in the wrong folder

## 7. Review and merge

You're done when it's merged. To get there:

1. CodeRabbit's threads are resolved, and CI is green. If a failure has nothing to do with your change, say so in a comment and don't fix it here.
2. The table ran in a real fleetd, not only the harness.
3. **A person, not an AI agent, marks the pull request ready for review.** GitHub can't merge a draft, and this click means "I've read it and stand behind it".
4. Fleet's on-call engineer routes pull requests from the community, usually within a business day. The product group's engineering manager and a Product Designer decide, and an engineer reviews and runs it. Answer within a week: after that, a quiet community pull request goes back to draft.
5. A Fleet engineer squash-merges it. The table reaches hosts in the next fleetd release, which has a separate schedule from the Fleet server.
