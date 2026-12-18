# How to run Fleet GitOps at enterprise scale

*A GitOps repo that works for one admin and fifty hosts needs more structure once a dozen engineers, five teams, and fifty thousand hosts depend on it. Here's how to lay it out and protect it.*

## Key takeaways

- **One repo, organized by fleet, scales further than you'd expect.** A file per fleet and shared folders per platform let several teams work side by side, and Fleet runs its own devices this way.

- **Exactly one repo should own org-wide settings.** Anything missing from your YAML gets reset, and Fleet's starter workflow deletes fleets it doesn't see by default. If configuration ever spans more than one repo, decide up front which repo is authoritative for what.

- **CODEOWNERS turns a directory structure into an ownership model.** Map each fleet file and platform folder to the team responsible for it, and let your security team own policies everywhere, so the right people review every change automatically.

- **Branch protection makes review mandatory.** Require pull requests, approvals from code owners, and fresh approvals after new commits, and block direct and force pushes to your default branch.

- **A required dry run catches most mechanical mistakes before any device sees them.** Mark the `fleetctl gitops --dry-run` check as required and keep branches up to date before merge, so invalid YAML or a profile Fleet would reject never reaches production. Review and the other guardrails cover what a dry run can't.

- **Least-privilege tokens and GitOps mode close the side doors.** A dedicated API-only GitOps user per pipeline limits the blast radius of a leaked token, and GitOps mode stops anyone from undoing a reviewed change in the UI.

<a purpose="cta-button" href="https://fleetdm.com/docs/configuration/yaml-files">See the GitOps reference</a>

Fleet's [GitOps YAML reference](https://fleetdm.com/docs/configuration/yaml-files) and the `fleetctl new` starter repo are built around a single team managing a single Fleet instance. That's the right place to start, and it's not where most enterprises stay.

Once a second team starts managing its own devices, a security team wants a say in compliance policies, and a separate infrastructure group shows up with Linux servers, the question changes. It's no longer "how do I write this YAML." It's "how do several teams change the same source of truth safely, with the right reviewers, and without any one person able to push a mistake to every device." That's a repository and process problem, and Git already has good answers for it.

A note on terms: in this article, a "team" is a group of people, and a "fleet" is a group of hosts. Earlier versions of Fleet called fleets "teams," so if you've used Fleet for a while, keep the two apart as you read.

## Start from one repo, organized by fleet

`fleetctl new` scaffolds a repo with `default.yml` for org-wide settings, one file per fleet under `fleets/`, shared `labels/`, and a folder per platform and artifact type under `platforms/` (`policies/`, `reports/`, `software/`, `scripts/`, `configuration-profiles/`, and so on). Each fleet file pulls from those folders with `paths:` glob patterns like `../platforms/macos/configuration-profiles/*.mobileconfig`, so a policy, script, or profile is defined once and reused by every fleet that references it.

The starter repo comes with two fleets, `workstations` and `personal-mobile-devices`. It also includes `platforms/all/` for policies and reports that apply to every platform, and `AGENTS.md`, `CLAUDE.md`, and a `fleet-gitops` skill under `.agents/skills/` so AI coding assistants follow the same conventions. Here's that layout after an infrastructure team adds a `servers` fleet and the repo gets a `CODEOWNERS` file:

```
fleet-gitops/
├── default.yml
├── fleets/
│   ├── workstations.yml
│   ├── personal-mobile-devices.yml
│   └── servers.yml
├── labels/
├── platforms/
│   ├── all/
│   ├── macos/
│   ├── windows/
│   ├── linux/
│   ├── ios/
│   ├── ipados/
│   └── android/
├── .agents/skills/fleet-gitops/
├── AGENTS.md
├── CLAUDE.md
└── .github/
    ├── CODEOWNERS
    └── workflows/
```

This layout holds up at scale. Fleet manages its own laptops, mobile devices, and servers from a single repo, with a fleet file apiece for workstations, servers, testing and QA, and company-owned and personal mobile devices, all drawing from shared folders. Allen Houchins, who leads IT at Fleet, explains how that setup evolved in [What I have learned from managing devices with GitOps](https://fleetdm.com/guides/what-i-have-learned-from-managing-devices-with-gitops).

The pattern generalizes: one fleet file per group of hosts a team owns, and shared folders for everything that isn't specific to one fleet. When a CVE requires a policy change, you fix it in one file and every fleet that references it picks up the change on the next merge. You don't need a repo per team to separate ownership. You need a directory structure that reflects it, and the governance described below.

## Decide which repo owns what

Fleet GitOps is declarative. In the words of the reference docs, "any settings not defined in your YAML files will be reset to the default values or deleted." That's what makes GitOps trustworthy, and it's also why ownership has to be unambiguous before a second repo or pipeline enters the picture.

Two rules keep multi-team setups out of trouble:

First, only one repo holds `default.yml`. Org-wide settings, global labels, and integrations are defined in a single place. Two pipelines applying different versions of org-wide settings to the same Fleet instance will overwrite each other on every run.

Second, know what `--delete-other-fleets` does before you split. `fleetctl gitops` on its own only touches the fleets in the files you pass it with `-f`. The GitHub Action and GitLab pipeline that `fleetctl new` generates, however, pass `--delete-other-fleets` by default whenever the repo has a `default.yml`, which deletes any fleet in Fleet that isn't defined in that repo. In a single repo that's exactly what you want: removing a fleet file removes the fleet. If some fleets live in a second repo, set the action's `delete-other-fleets` input to `false` in the repo that holds `default.yml`, or every apply will delete the other repo's fleets. The starter script already turns deletion off in repos that contain only fleet files.

For most organizations, one repo with clear CODEOWNERS is simpler and safer than several repos. Reach for separate repos when a group needs genuinely separate administration, such as a business unit with its own Git organization, and give each of those repos only its own fleet files and a fleet-scoped token.

## Route every change to the right reviewers with CODEOWNERS

A `CODEOWNERS` file maps paths to the people or teams responsible for them. GitHub and GitLab both request those owners as reviewers automatically on any pull request that touches their paths, and branch protection (next section) can require their approval before merge. Fleet's own repo uses this for its `it-and-security` directory, which holds the GitOps configuration for Fleet's own devices.

In a multi-team repo, split ownership along the same lines as your directory structure:

```
# Fallback owner for anything not matched below
*                             @acme/endpoint-platform

# Org-wide settings, CI, and this file
/default.yml                  @acme/endpoint-platform
/.github/                     @acme/endpoint-platform

# Fleets
/fleets/workstations.yml              @acme/client-engineering
/fleets/personal-mobile-devices.yml   @acme/client-engineering
/fleets/servers.yml                   @acme/infrastructure

# Platforms
/platforms/macos/             @acme/mac-engineering
/platforms/windows/           @acme/windows-engineering
/platforms/linux/             @acme/infrastructure

# Security reviews compliance policies on every platform, including platforms/all/
/platforms/*/policies/        @acme/security

# Network engineering approves Wi-Fi and 802.1X profiles
/platforms/macos/configuration-profiles/wifi-*.mobileconfig    @acme/network-engineering
/platforms/windows/configuration-profiles/wifi-*.xml           @acme/network-engineering
```

A few details make the difference between CODEOWNERS that works and CODEOWNERS that doesn't:

- The last matching pattern wins. Put broad rules first and specific ones after. In the example above, macOS policies belong to `@acme/security`, not `@acme/mac-engineering`, because the policies rule comes later.
- Multiple owners on one line means any one of them can approve. If both the platform team and security need to sign off on a policy, CODEOWNERS alone won't enforce that. Add the second check as a required reviewer team or a team agreement.
- Own the guardrails themselves. Assign `/.github/` (which contains `CODEOWNERS` and your workflow files) to a small platform team, so nobody can loosen review requirements or edit the pipeline without that team's approval.
- Owners need write access. On GitHub, a team or user listed in CODEOWNERS must have write permission to the repo, or their approval won't count.
- Give specialist teams individual profiles. Wi-Fi, 802.1X, and certificate profiles can lock users off the network if they're wrong, so many organizations want network or security engineering to approve them. A CODEOWNERS line per profile, like the last two in the example, handles this. Fleet signs Apple configuration profiles when it sends them, so a device installs the profile that went through review, with only Fleet's variables filled in. That makes for a clean compliance story.

On GitLab, code owner approvals and required approval rules both need GitLab Premium or Ultimate. GitLab Free can't require any approvals before merge.

## Protect the default branch

CODEOWNERS decides who should review. Branch protection makes the review mandatory. On GitHub, configure a branch protection rule or ruleset for `main` (**Settings** > **Branches** or **Settings** > **Rules** > **Rulesets**) with at least these settings:

- **Require a pull request before merging**, with **Require approvals** set to at least one. Many larger enterprises use two for production repos.
- **Require review from Code Owners**, so each changed file needs approval from its owning team.
- **Dismiss stale pull request approvals when new commits are pushed**, so an approval covers the code that's merging.
- **Require approval of the most recent reviewable push**, so the person who pushed the last change can't be the one who approves it.
- **Require status checks to pass before merging** and **Require branches to be up to date before merging**, covered in the next section.
- Leave **Allow force pushes** and **Allow deletions** off, and turn on **Do not allow bypassing the above settings** so admins follow the same rules. If you need an emergency path, grant bypass to a small, named group and audit its use.

GitLab offers the same controls through protected branches, merge request approval rules, and the **Pipelines must succeed** merge check (**Settings** > **Merge requests** > **Merge checks**). That check blocks a merge when no pipeline ran, and a skipped pipeline also blocks unless **Skipped pipelines are considered successful** is on. The pipeline `fleetctl new` generates runs on every merge request, so it works with this setting as is.

The point isn't bureaucracy. Every change to your devices now has an author, at least one reviewer who owns the affected configuration, and a permanent record in Git history. When something does go wrong, [reverting a bad change](https://fleetdm.com/guides/revert-a-bad-change-in-gitops) is a pull request away.

## Make the dry run a required check

Review catches intent problems. A dry run catches most mechanical mistakes: invalid YAML, a profile Fleet will reject, a policy referencing a label that doesn't exist. It confirms that Fleet will accept the configuration, not that the configuration is what you meant. A file attached to the wrong fleet, or a change to a shared file that reaches fleets whose owners never reviewed it, passes a dry run. The dry run also skips validating profiles that contain a `$FLEET_SECRET_` variable, and some failures only show up on the device. That's why the dry run sits alongside review and the other guardrails in this article, not in place of them.

The workflow `fleetctl new` generates already runs `fleetctl gitops --dry-run` on every pull request and runs a real apply only when changes merge to `main`. What it can't do on its own is block a merge.

To make the dry run a gate, add its check (the generated GitHub workflow's job is named `fleet-gitops`) under **Require status checks to pass before merging**. Then a failing dry run blocks the merge button instead of showing a red X someone can click past.

A few details matter here:

- Require branches to be up to date. A dry run validates the pull request against the repo as it was when the check ran. If another pull request merges first, the combined result may differ. Requiring an up-to-date branch reruns the check against what will merge. When several teams merge every day, that means a lot of rebasing. A [merge queue](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/configuring-pull-request-merges/managing-a-merge-queue) does the same job without the manual work (see the workflow changes below).
- Don't add path filters to the required workflow. On GitHub, a required check that's skipped because of a `paths:` filter stays pending and blocks the merge. The generated workflow runs on every change for this reason.
- The dry run needs a real token. `fleetctl gitops --dry-run` authenticates to Fleet and validates against its current state. It only skips the final apply. Plan your secrets accordingly, especially for pull requests from forks.
- Keep applies from overlapping, but give dry runs their own lane. The generated GitHub workflow puts every run in a single `concurrency` group, so two applies never race each other. GitHub keeps only one pending run per group, though, and a newer run cancels the one waiting. In a busy repo, that can cancel a required dry run, which then blocks the merge until someone reruns it. The GitLab pipeline's `resource_group` queues jobs instead of canceling them, so this only affects GitHub.
- Let the nightly run catch drift, and watch it. The generated GitHub workflow reapplies `main` every night, which reverts any change made outside the repo. The GitLab pipeline has a rule for scheduled runs, but nothing runs until you create a pipeline schedule under **Build** > **Pipeline schedules**. Alert on failed nightly runs, too. The workflow installs the `fleetctl` version that matches your Fleet server, so a Fleet upgrade can reject configuration that applied cleanly the day before, with no change in the repo. For example, starting in [Fleet 4.94.0](https://fleetdm.com/releases/fleet-4-94-0), `fleetctl gitops` fails when a label's name or description is longer than 255 characters.

To give dry runs their own concurrency group and support a merge queue, change these parts of the generated GitHub workflow:

```yaml
on:
  # Keep the existing push, pull_request, workflow_dispatch, and schedule triggers.
  merge_group:

# Applies share one group. Each pull request or merge queue entry gets its own.
concurrency:
  group: ${{ github.workflow }}-${{ (github.event_name == 'pull_request' || github.event_name == 'merge_group') && github.ref || 'apply' }}
  cancel-in-progress: ${{ github.event_name == 'pull_request' }}

jobs:
  fleet-gitops:
    steps:
      # ...
      - name: Apply latest configuration to Fleet
        uses: ./.github/fleet-gitops
        with:
          dry-run-only: ${{ (github.event_name == 'pull_request' || github.event_name == 'merge_group') && 'true' || 'false' }}
```

Update `dry-run-only` along with the trigger. Without that change, a merge queue run applies the configuration to Fleet before the pull request merges.

## Give automation least privilege

The token your pipeline uses can change every device in its scope, so treat it accordingly. Fleet has a dedicated `gitops` role for this. A user with the `gitops` role must be API-only, so it can apply configuration but can't sign in to the Fleet UI. Create one with `fleetctl`:

```sh
fleetctl user create --name GitOps --email gitops@example.com \
  --global-role gitops --api-only
```

API-only users authenticate with their API token only, so don't pass `--password`. `fleetctl` returns an error if you do.

On any Fleet tier, the `gitops` role can be granted globally. On Fleet Premium, it can also be scoped to a single fleet, so a pipeline that only manages `fleets/servers.yml` can't reconfigure workstations even if its workflow is misconfigured or its token leaks. Give each pipeline its own token rather than sharing one global token across every team.

Store tokens as CI secrets, never in the repo. Reference other credentials in your YAML as environment variables, which `fleetctl` fills in from CI secrets at run time, so they never appear in Git history. On GitHub, scoping secrets to a [deployment environment](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments) with required reviewers adds one more checkpoint: the production apply waits for an approver before it can read the token.

## Keep teams and environments as separate concerns

It's tempting to solve "multiple teams" and "staging versus production" with the same directory split. Resist that. Team ownership answers who reviews and merges a change. Environment answers where that change lands before it reaches every device. [Set up Fleet GitOps for staging and production](https://fleetdm.com/guides/set-up-gitops-for-staging-and-production) walks through the two approaches that work, separate repos or separate branches, and how to scope secrets for each.

Your team structure (fleet files, shared folders, and CODEOWNERS) stays the same whichever environment approach you choose.

Inside a single instance, a test fleet gives you a lightweight canary. Fleet's own repo has a `testing-and-qa` fleet for exactly this. Roll out a new profile or software package by referencing it from the test fleet's file first, confirm it behaves on real devices, then add it to production fleets in a follow-up pull request.

## Make the repo the only way in

All of these guardrails assume changes go through Git. [GitOps mode](https://fleetdm.com/guides/gitops-mode) enforces that. Set `gitops_mode_enabled: true` and a `repository_url` under `org_settings.gitops` in `default.yml`, and Fleet's UI shows every GitOps-managed section as read-only, with a tooltip pointing people to your repository. GitOps mode requires Fleet Premium.

Without it, an admin with UI access can undo a change that three reviewers approved, and nothing in the repo shows it happened until the next apply overwrites it. With it, the pull request is the only way in.

Two things stay outside Git on purpose:

- Exceptions. Multi-team organizations often need some resources managed in the UI, like a pilot group's labels or software one team installs by hand. GitOps mode supports [exceptions](https://fleetdm.com/guides/gitops-mode#exceptions) for labels, software, and enroll secrets. You turn them on in the UI under **Settings** > **Integrations** > **Change management**, not in YAML. For a manual label whose hosts are managed in the UI, leave the `hosts` key out of the YAML entirely. Setting `hosts: []` removes every host added in the UI on each GitOps run.
- Device actions. GitOps manages configuration, not one-off actions. Locking or wiping a device, running a script once, and other help desk work stay in the UI and API, controlled by [user roles](https://fleetdm.com/guides/role-based-access). Nobody should wait for a pull request and a CI run to lock a lost laptop.

## Watch for patterns that break at scale

These problems come from real customer repos. None of them fail a dry run, and all of them get worse as more teams share a repo.

- Copies of shared files fork silently. When one team owns `platforms/macos/` and another owns a fleet file, the easy path is to copy a shared profile into a folder the second team controls. When someone fixes the original, the copy keeps the old behavior. One customer had a fix to a shared profile undone on 8 fleets for about a month, because those fleets were created from a copy made before the fix. Make "reference, don't copy" a rule from day one, and back it with a CI check for duplicate `PayloadIdentifier` values across folders.
- Profile identifiers collide. If two teams ship profiles with the same `PayloadIdentifier`, one overwrites the other on the host. A naming convention that puts the owning team or scope in the identifier prevents this.
- Shared folders cut both ways. Fixing a profile once and having every fleet pick it up is the point. It also means the team that owns a shared folder can change every fleet that references it, without review from the teams that own those fleets. Roll shared changes out through the test fleet first, or add a CI step that lists which fleet files reference the changed files.
- Glob options apply to every file they match. Every option on a `paths:` entry, like `labels_include_any` or `self_service`, applies to every file the glob matches. When a team needs to scope individual files with labels, give those files their own `path:` entries. Keep mutually exclusive variants in a folder no glob matches, or a variant added there ships to every host.
- Fleet files drift. New fleets usually start as copies of an existing fleet, then slowly diverge in self-service categories, setup experience settings, and more. Some customers pick one fleet as the reference and have CI compare the others against it, with intentional differences recorded in an exceptions file along with the reason.
- Your organization has rules a dry run doesn't know. One business unit's branded software on another unit's fleet is valid YAML. So are two teams' profiles sharing an identifier. Add CI checks for the rules only your organization knows. The `validate.py` script that `fleetctl new` includes under `.agents/skills/fleet-gitops/scripts/` is a good starting point.

## Structure first, then scale

None of this requires exotic tooling. It's a directory layout, a CODEOWNERS file, a few branch protection settings, and a workflow Fleet already generates for you. The difference at enterprise scale is whether those guardrails exist before ten engineers start merging changes that reach every device, or get added after the first incident shows why they matter.

## See it live

- **Get a demo** of Fleet: [fleetdm.com/contact](https://fleetdm.com/contact)
- **Join a free GitOps workshop**: [fleetdm.com/gitops-workshop](https://fleetdm.com/gitops-workshop)

<meta name="articleTitle" value="How to run Fleet GitOps at enterprise scale">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="category" value="articles">
<meta name="publishedOn" value="2026-12-14">
<meta name="description" value="Repo layout, CODEOWNERS, branch protection, and required dry runs for running Fleet GitOps across many teams and fleets.">
