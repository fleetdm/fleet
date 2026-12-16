---
name: ai-profile-test
description: Propose a new prompt test case for the AI configuration profile generator's test suite and open a PR. Use when asked to "add a profile generator test", "propose a prompt test case", "add a test prompt for AI profiles", or when a generated profile came out wrong and the failure should become a regression test.
allowed-tools: Bash(git *), Bash(gh pr *), Bash(go vet ./pkg/profilegenerator/*), Bash(go test ./pkg/profilegenerator/*), Bash(go run ./cmd/profile-generator *), Read, Grep, Glob, Edit, WebFetch, WebSearch
effort: medium
---

Add a test case to `pkg/profilegenerator/eval/cases_data.go` and open a PR. The eval (`go run ./cmd/profile-generator eval`) runs every case in `testCases`, so adding the case registers it — don't edit the runner. fleetdm.com and BYO AI both use this generator. Arguments: $ARGUMENTS

Usage: `/ai-profile-test "<natural-language instruction>" [csp|mobileconfig|ddm|android]`

- The instruction is what an admin would type into the profile generator (e.g. `"Disable the camera"`). If not provided, ask for it.
- The profile type is inferred from the instruction when obvious (Windows policy → `csp`; Apple → `mobileconfig` or `ddm`; Android → `android`). Ask only if genuinely ambiguous.

## Step 1: Branch off main

The test cases file only exists on `main` — your current branch (e.g. an RC branch) may not have it.

```
git fetch origin
git checkout -b add-profile-test-<short-slug> origin/main
```

## Step 2: Check for existing coverage

Read every entry in `testCases` in the cases file. If an existing case already exercises the same concrete setting — the same CSP policy node, mobileconfig payload key, or DDM setting key — with the same intended behavior, or a near-identical instruction, STOP and report the overlap to the user instead of opening a PR. Sweep by the exact key name (e.g. `RemovableDiskDenyWriteAccess`), not just by instruction wording.

Sharing a payload type or DDM declaration type alone is NOT duplicate coverage — the suite deliberately has multiple cases per declaration (e.g. `ddm-beta-enroll` and `ddm-beta-block` both use `softwareupdate.settings`; the two intelligence cases share `intelligence.settings`). A new setting inside an already-covered declaration or payload still needs its own case.

## Step 3: Verify the mechanism against vendor docs

Do NOT write assertions from memory — a plausible-but-wrong key produces a test that enforces the wrong output forever. Confirm the exact key names, casing, value types, and allowed values:

- **csp**: Microsoft CSP reference (`learn.microsoft.com/en-us/windows/client-management/mdm/`) — exact OMA-URI node path, `Format`, allowed values.
- **mobileconfig**: Apple's per-payload YAML schemas (`github.com/apple/device-management`, `mdm/profiles/` — e.g. `com.apple.applicationaccess.yaml`) — `PayloadType`, key names with exact casing, value types, allowed values. The rendered docs (`developer.apple.com/documentation/devicemanagement/profile-specific-payload-keys`) cover the same payloads but are JS-rendered; the YAML is easier to fetch and is the source the docs are built from.
- **ddm**: Apple's declarative device management schemas (same repo, `declarative/declarations/`) — declaration `Type` and payload keys.

Keep the URL(s) you verified against — they go in the PR body so the reviewer can check the assertions without redoing the research.

## Step 4: Write the case

Read the `Case` and `Expect` comments in `pkg/profilegenerator/eval/cases.go` first — they document the assertion design. Then follow the file's conventions:

- `ID`: `<profileType>-<short-slug>`, unique across the file.
- `Platform`: `windows`, `apple`, or `android`. For an Apple case, set `RoutesTo` to the profile type the router should pick (`mobileconfig` or `ddm`).
- `Instructions`: phrased the way an admin would type it, matching the tone of neighboring cases. Don't name the platform — the profile type implies it.
- `Expect`: substring assertions only (compared with all whitespace stripped):
  - `MustContain` / `MustNotContain`: raw substrings.
  - `MustContainElement` / `MustNotContainElement`: `{tag, value}` pairs, e.g. `{"Format", "int"}` or `{"key", "autohide"}` — XML only (csp and mobileconfig). In a DDM or Android case they never match the JSON output and a `MustNotContainElement` silently passes. JSON cases express keys and values as raw `MustContain` / `MustNotContain` substrings like `"\"MinorPeriodInDays\":30"`, following the existing DDM cases.
  - Bind a value to its key as one adjacent-pair substring — whitespace stripping makes `"<key>allowBookstore</key><true/>"` work. Asserting the key and the value separately lets a value elsewhere in the profile satisfy the check.
  - `MustNotContainOutsideCDATA`: `MustNotContain` with CDATA sections blanked first — for rules about the profile itself rather than a document it transports (e.g. `"<?xml"` in a CSP case whose CDATA carries a WLANProfile).
  - Assert against the tempting wrong answers too: the lookalike key that doesn't do what the instruction asks, wrong casing, `bool` where the CSP wants `int`, an inverted value.
- `ReadByEye`: only for properties assertions can't express (one dict per payload domain, distinct PayloadUUIDs, single-line CDATA). Omit otherwise.
- Do NOT set `Canary: true` — canaries are a curated set of exact-substring sentinel cases, not a flag for new proposals.
- Append the case to the end of its section, marked by the ASCII-art banners: `CSP`, `MOBILECONFIG` (all Apple cases, DDM included), or `ANDROID`. Cases that expect a decline go under `NEGATIVE CASES`.

## Step 5: Validate

Always: `go vet ./pkg/profilegenerator/eval/` and `go test ./pkg/profilegenerator/eval/`.

If an Anthropic API key is available, run the case for real (it spends API money — a few cents per run). The eval checks each generation, including the 10s latency budget, and reports how often it passes:

```
ANTHROPIC_API_KEY='…' go run ./cmd/profile-generator eval --case <id> --repeats 3
```

Skipping this when no key is available is fine — but the PR body must say whether the case was run against the live model or not.

## Step 6: Open the PR

1. Commit with a subject like `Profile generator: add test case for <thing>`.
2. Push and open a PR against `main` with the body built from `.github/pull_request_template.md` (the `check-pr-template` CI check fails freeform descriptions).
3. The body must include: what the case asserts and why, the vendor doc URL(s) from Step 3, whether the case was run against the live model, and the `go run ./cmd/profile-generator eval --case <id> --repeats 5` command for the reviewer.
