---
name: fleet-extension
description: Build, test, and contribute custom osquery tables and extensions for Fleet. Use whenever someone wants data osquery or fleetd doesn't report yet, even if they never say "extension" ("I need a table that shows…", "can Fleet report on…", "turn this command's output into something I can query"), and whenever a task touches orbit/pkg/table, a .ext binary, extensions.load, osquery-go, fleetd_tables, or a new schema/tables/*.yml file. Covers checking whether the data or the name already exists, Go vs. C++ vs. Python, writing code that's safe as root/SYSTEM, testing against real osquery, deploying a standalone extension ("my extension won't load", "no such table"), porting it into fleetd, and the story, draft pull request, and CodeRabbit review that get it merged.
compatibility: Needs a checkout of the Fleet repo, a bash shell, git, Go, and network access. Docker is optional (tests as root on Linux), and so is the gh CLI (filing the story and pull request).
---

# Fleet extensions and fleetd tables

This is the cross-agent entry point (Codex, Cursor, GitHub Copilot, Gemini CLI, and other agents that read `.agents/skills/`) for the `fleet-extension` skill. The skill lives at `.claude/skills/fleet-extension/` in the root of this repository, with its `references/`, `scripts/`, and `assets/` folders, so every agent follows the same instructions.

Read `.claude/skills/fleet-extension/SKILL.md` now and follow it exactly as if it were this file. Its relative links (`references/...`) resolve from that folder.
