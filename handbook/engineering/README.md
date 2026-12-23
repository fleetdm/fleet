# Engineering

This handbook page details processes specific to working [with](#contact-us) and [within](#responsibilities) this department.


## Team

| Role                            | Contributor(s)           |
|:--------------------------------|:-----------------------------------------------------------------------------------------------------------|
| Chief Technology Officer (CTO)  | [Luke Heath](https://www.linkedin.com/in/lukeheath/) _([@lukeheath](https://github.com/lukeheath))_
| Engineering Manager (EM)        | <sup><sub> _See [🛩️ Product groups](https://fleetdm.com/handbook/company/product-groups#current-product-groups)_ </sup></sub>
| Tech Lead (TL)                  | <sup><sub> _See [🛩️ Product groups](https://fleetdm.com/handbook/company/product-groups#current-product-groups)_ </sup></sub>
| Quality Assurance Engineer (QA) | <sup><sub> _See [🛩️ Product groups](https://fleetdm.com/handbook/company/product-groups#current-product-groups)_ </sup></sub>
| Software Engineer (SWE)         | <sup><sub> _See [🛩️ Product groups](https://fleetdm.com/handbook/company/product-groups#current-product-groups)_ </sup></sub>


## Contact us

- To **make a request** of this department, [create an issue](https://fleetdm.com/handbook/company/product-groups#current-product-groups) and a team member will get back to you within one business day. (If urgent, mention a [team member](#team) in the [#help-engineering](https://fleetdm.slack.com/archives/C019WG4GH0A) Slack channel.)
  - Any Fleet team member can [view the kanban boards](https://fleetdm.com/handbook/company/product-groups#current-product-groups) for this department, including pending tasks and the status of new requests.
  - Please **use issue comments and GitHub mentions** to communicate follow-ups or answer questions related to your request.


## Responsibilities

The 🚀 Engineering department at Fleet is directly responsible for writing and maintaining the [code](https://github.com/fleetdm/fleet) for Fleet's core product and infrastructure.


### Write a feature guide 

We write [guides](https://fleetdm.com/guides) for all new features. Feature guides are published before the feature is released so that our users understand how the feature is intended to work. A guide is a type of article, so the process for writing a guide and article is the same.

1. Review and follow the [Fleet writing style guide](https://fleetdm.com/handbook/company/communications#writing).
2. Make a copy of a guide in the [/articles](https://github.com/fleetdm/fleet/tree/main/articles) directory and replace the content with your article. Make sure to maintain the same heading sizes and update the metadata tags at the bottom.
3. Open a new pull request containing your article into `main` and add the pull request to the milestone this feature will be shipped in. The pull request will automatically be assigned to the appropriate reviewer.


### Stories and bugs


#### Create an engineering-initiated story

Engineering-initiated stories are types of user stories created by engineers to make technical changes to Fleet. Technical changes should improve the user experience or contributor experience. For example, optimizing SQL that improves the response time of an API endpoint improves user experience by reducing latency. A script that generates common boilerplate, or automated tests to cover important business logic, improves the quality of life for contributors, making them happier and more productive, resulting in faster delivery of features to our customers.

It's important to frame engineering-initiated user stories the same way we frame all user stories. Stay focused on how this technical change will drive value for our users.

Engineering-initiated stories are for work that no customer or stakeholder has directly asked for but that makes Fleet better. If any of the following apply, the issue should go through normal product prioritization instead of being labeled `~engineering-initiated`:

- The work was motivated by a **customer report or request** (has a `customer-*` label).
- The issue is a **bug or defect** (has a `~released bug` or `bug` label).
- The issue is a **postmortem action item** (has a `~postmortem-action-item` label).

These categories compete for priority in the normal product pipeline so that product and customer stakeholders have full visibility into the work being done on their behalf.

**To file the story:**

1. Create a new engineering-initiated story using the [new story template](https://github.com/fleetdm/fleet/issues/new?assignees=lukeheath&labels=story,~engineering-initiated&projects=&template=story.md&title=). Make sure the `~engineering-initiated` label is added, the `:product` label is removed, and the engineering output and architecture DRI (@lukeheath) is assigned.

2. Remove the "Product" section and checklist from the issue description.

3. Create the issue. The new user story will be automatically placed in the "New Requests" column of the [engineering GitHub board](https://github.com/orgs/fleetdm/projects/73). If you feel the issue is urgent, tag your EM or the engineering output and architecture DRI (@lukeheath) in a comment.

**To draft the story:**

The engineering output and architecture DRI reviews and triages engineering-initiated stories weekly on the [Engineering board](https://github.com/orgs/fleetdm/projects/73) and selects stories to prioritize for drafting by placing it in the "Ready" column and assigning an engineer.

1. The assigned engineer is responsible for completing the user story drafting process by completing the specs and [defining done](https://fleetdm.com/handbook/company/product-groups#defining-done). Move the issue into "Drafting" on the correct product group's board and populate all TODOs in the issue description, define implementation details, and draft the first version of the test plan.

2. When all sections have been populated, assign the story to the product group's EM. The EM will bring the story to [weekly user story review](https://fleetdm.com/handbook/company/product-groups#user-story-reviews), and then to estimation before prioritizing into an upcoming release.

> We prefer the term engineering-initiated stories over technical debt because the user story format helps keep us focused on our users and contributors.


#### Fix a bug

All bug fix pull requests should reference the issue they resolve with the issue number in the description. Please do not use any [automated words](https://docs.github.com/en/issues/tracking-your-work-with-issues/linking-a-pull-request-to-an-issue#linking-a-pull-request-to-an-issue-using-a-keyword) since we don't want the issues to auto-close when the PR is merged.


#### Route a Fleet-maintained app (FMA) request or bug

When a GitHub issue or request relates to a Fleet-maintained app (FMA), add the `~fma` label. That label alone is enough to surface the issue on the [Fleet-maintained apps project board](https://github.com/orgs/fleetdm/projects/116).

Do not add the `:help-solutions-consulting` label to FMA-related issues. That label routes to the Solutions Consulting board, not the FMA board.


#### Handle a security report

Security reports arrive through Fleet's [vulnerability disclosure program on Bugbop](https://bugbop.com/programs/b5f2f20e-fe4d-466b-a474-6db65b4d2bb3), [GitHub security advisories](https://github.com/fleetdm/fleet/security/advisories) on fleetdm/fleet, and the security inbox named in the [repository security policy](https://github.com/fleetdm/fleet/security/policy). The security triage DRI (see [rituals](https://fleetdm.com/handbook/engineering#rituals)) checks all three every business day, confirms each report, talks to the reporter, and files valid findings in the private [fleetdm/security](https://github.com/fleetdm/security) repo. 

**Triage with Claude Code.** Open the fleetdm/fleet repo in Claude Code and run `/security-triage`. The skill walks you through the daily intake pass and each report after that: acknowledging the reporter, checking for duplicates, verifying the claim against `main`, rating severity, filing the fleetdm/security issue with the right labels and assignee, and keeping the reporter updated until the fix ships. Run it once a day for the intake pass, and again whenever a new report or reporter reply comes in. To do this work, the DRI needs maintainer access to fleetdm/security and [fleetdm/confidential](https://github.com/fleetdm/confidential), staff access to the Bugbop program, and access to the security inbox.

**When triage is done.** A report is either accepted or rejected. If rejected, the reporter is told why. If accepted, it's filed as an issue in our security repo and assigned to an Engineering Manager, who is responsible for following up with a fix.


**Keep customers and vulnerability details private.** If a report names or otherwise identifies a Fleet customer, keep that context in fleetdm/confidential and link to it. Never copy customer-identifying details or `customer-*` labels into fleetdm/security. Never describe the vulnerability in a public pull request, commit, or changes file.

**Severity timelines:**

- **Critical:** Cut a patch release as soon as the fix is ready. Do not wait for the next scheduled release.
- **High:** Merge the fix into `main` within the next **2-3 weeks**. Schedule the fix for the next patch release.
- **Medium:** Address in the next minor release.

The remediation deadlines Fleet commits to are in the [vulnerability management policy](https://fleetdm.com/handbook/it/security#vulnerability-management). When a fix will miss one, the CTO documents an exception on the issue following that policy before the deadline passes, not after.

**New High reports during an in-flight patch:**

When a patch release branch has already been cut to ship previously fixed High issues, newly reported High issues should be scheduled for the patch release *after* the in-flight one. This keeps the in-flight patch focused and avoids destabilizing it with last-minute additions.

**Exception for high-impact reports:** If we believe a newly reported High issue would affect a large number of customers, we pull it into the in-flight patch instead of deferring it. The EM and on-call engineer make this call.

**Close the issue when the fix merges.** Closing the fleetdm/security issue is what stops the compliance clock, so it happens at merge, not at release. The `/security-triage` skill closes the issue, keeps the fix in release QA, and records the advisory follow-ups when you tell it a fix has merged.


#### Stage a fix for a security report

All conversation about an unfixed vulnerability stays in the private [fleetdm/security](https://github.com/fleetdm/security) repo — never cross-post details, reproduction steps, or affected components into the public `fleet` repo.

**Keep the fix obscure in public history.** Fleet's commit log and open PRs are public, so anyone watching can correlate a vague commit with the upcoming release. Write the PR title and commit message so a reader cannot identify the vulnerability:

- Do not reference the security report, advisory, or CVE.
- Do not describe the bug or its impact in terms a reporter would recognize.
- Frame the change as a routine refactor, hardening, or input-validation improvement — whatever is least surprising for the files touched.
- Keep the diff scoped to the fix; avoid bundling unrelated cleanup that makes the change look larger or more interesting than it is.
- Do not use `Resolves: #<ticket>` or any other link back to the security ticket — that would expose the ticket number publicly.

**Private security advisory fork.** If the fix itself would tip off an attacker (for example, the patch is small and the vulnerable code path is obvious from the diff), develop it in the private fork attached to a GitHub [security advisory](https://docs.github.com/en/code-security/security-advisories/working-with-repository-security-advisories/about-repository-security-advisories) instead of an open PR. Either way, once the PR merges to `main` the change is in public history — coordinate the merge with the patch release so the fix ships immediately.

**Link the PR back to the security ticket.** Since the PR description can't reference the security issue, post a comment on the fleetdm/security ticket with the PR URL when the PR opens (and again when it merges). That's how we maintain the audit trail without exposing the link publicly.


### Pull request etiquette

This applies to anyone who opens a pull request in the Fleet repo. That includes engineers in the owning product group, Fleeties from other groups, members of the Customer Success team, and open source contributors.

1. **Ask before starting something large.** Comment on the issue, or ask in the owning [product group's](https://fleetdm.com/handbook/company/product-groups#current-product-groups) Slack channel, before writing a lot of code. The Engineering Manager knows whether the work is already underway and whether the approach fits. They can also say when the group can review it.

2. **Keep the change small.** A small pull request gets reviewed sooner than a large one. When a change has to be large, split it into pieces that each stand on their own. Explain in the description how they fit together.

3. **Use a draft pull request until the work is done.** Draft tells reviewers the pull request isn't waiting on them yet. Take it out of draft once:
   - The change does what the linked issue asks, and nothing more.
   - Automated tests cover the change and CI passes.
   - You have read your own diff and QA'd the change yourself.
   - The submitter checklist in the description is filled in.
   - Any user-visible change includes a screenshot or recording.

4. **Hand off the pull request before time off.** Follow [taking time off](https://fleetdm.com/handbook/company/communications#taking-time-off) to note that you'll be out, move the change back to draft, or name someone who has agreed to take it over.


### Community contributions

Fleet values every community contribution. We want to be upfront about how our engineering workflow has evolved so contributors know what to expect.

Fleet uses AI tools extensively to accelerate code development. This means that writing code is no longer the team's bottleneck. Instead, the primary engineering work has shifted to deep code review: understanding the design, evaluating architecture decisions, assessing security implications, and ensuring the team fully owns every line that ships. Fleet is committed to understanding every line of code that goes into the product, regardless of who wrote it.

Because of this shift, the review effort for any change is the same regardless of who wrote the code. Every contribution receives the same depth of review that Fleet applies to its own work. Larger or more complex PRs may take longer to review as the team fits them into their planned work. Bug reports with clear reproduction steps, feature requests, and design feedback remain especially valuable.

To route and review a community PR, see [review a community pull request](https://fleetdm.com/handbook/company/product-groups#review-a-community-pull-request).

#### Merge a community pull request

When merging a pull request from a community contributor:

- Ensure that the checklist for the submitter is complete.
- Verify that all necessary reviews have been approved.
- Merge the PR.
- Thank and congratulate the contributor.
- Share the merged PR with the team in the [#help-product-marketing channel](https://fleetdm.slack.com/archives/C01ALP02RB5) of Fleet Slack to be publicized on social media. Those who contribute to Fleet and are recognized for their contributions often become great champions for the project.


#### Close a stale community issue

If a community member opens an issue that we can't reproduce leave a comment asking the author for more context. After one week with no reply, close the issue with a comment letting them know they are welcome to re-open it with any updates.


#### Close a stale community PR

If a community PR hasn't had any updates or response from the author after one week, convert the PR to draft and add a comment tagging the author to let them know they are welcome to push any updates and convert it back to non-draft. After one year, our bot will auto-close it with a comment if it doesn't get updated.


### AI tooling

#### AI code review

Fleet uses AI code review tools to supplement human review on pull requests. Four options are available:

1. **GitHub Copilot**: Automatically reviews every PR for contributors with a Copilot seat. No action needed.
2. **CodeRabbit**: Available for free as an open source project. To request a review, add a comment on the PR: `@coderabbitai full review`.
3. **Qodo**: Available for free as an open source project. Qodo does not review PRs automatically. To request a review, add a comment on the PR: `/agentic_review`.
4. **BugBunny**: Focused on potential security issues. Use it when a change touches authentication, authorization, MDM, or other sensitive areas. To request a review, add a comment on the PR: `@BugBunnyBot security review`. Reviews take about 20 minutes, and results are posted back to the PR as comments and a check run.


#### AI coding tools

Fleet uses AI coding tools like [Kilo Code](https://kilocode.ai) and [Claude Code](https://docs.anthropic.com/en/docs/claude-code) to help contributors make changes to the codebase.

Engineers are expected to use Claude Code as part of their daily workflow, whether in the terminal, their IDE, or via Claude Cowork.

The right tool depends on the type of change:

- **GitOps YAML changes**: Kilo Code works great for making changes to Fleet's GitOps configuration files. IT uses this regularly.
- **Typo fixes and color values**: Kilo Code is fine for small, single-line changes like fixing typos in the product or updating specific color values.
- **Multiline code changes to the product**: Use Claude Code locally instead of Kilo Code. Run the code locally, confirm the change works, and open a PR from your GitHub account. This ensures:
  1. The same expectation applies to everyone: if you submit a PR to the product's code, you've run it locally and confirmed it works.
  2. The commit is attributed to your GitHub user account, not a bot.

> [Ownership](https://fleetdm.com/handbook/company#ownership) is one of Fleet's key values. When a bot opens a PR on your behalf, it's easier to feel detached from the change. Everyone should take ownership of code they contribute, especially when it's AI-generated.


#### Claude remote control

Claude Code's `/remote-control` command (currently in preview) lets engineers trigger a Claude Code session on their local machine from a remote surface, such as a Slack message or webhook. The session runs in the working directory where remote control was enabled, using the engineer's local git credentials and file access.

Use it for short, well-scoped tasks worth kicking off when you're away from your terminal: drafting a PR description from a pushed branch, running a script and reporting the output, or starting an investigation you'll review later.

Because remote-triggered sessions run as you, on your machine, take the following precautions:

- **Only enable trusted surfaces.** Anyone who can send the trigger can run commands as you.
- **Don't enable auto-approval for remote sessions.** You won't be at the keyboard to catch a bad tool call. Keep destructive actions gated on a prompt.
- **Stop the listener when you're done.** Treat it like any other long-running local server. Don't leave it open overnight or while traveling.
- **You still own the PR.** As with [AI coding tools](#ai-coding-tools), review any diff before merging. The remote trigger is a convenience, not a delegation of ownership.


### On-call


#### On-call engineer

Engineering Managers are asked to be aware of the [on-call engineer rotations](https://fleetdm.com/handbook/company/product-groups#on-call-engineer) and reduce estimated capacity for each release cycle accordingly. While it varies week to week considerably, the on-call responsibilities can sometimes take up a substantial portion of the engineer's time.

On-call engineers are available during the business hours of 9am - 5pm Central. The [on-call support SLA](https://fleetdm.com/handbook/company/product-groups#on-call-responsibilities) requires a 1-hour response time during business hours to any `@oncall` mention.

The on-call engineer is responsible for:

- Knowing [the on-call rotation](https://fleetdm.com/handbook/company/product-groups#on-call-engineer).
- Performing the [on-call responsibilities](https://fleetdm.com/handbook/company/product-groups#on-call-responsibilities).
- [Escalating community questions and issues](https://fleetdm.com/handbook/company/product-groups#escalations).
- Successfully [transferring the on-call persona to the next engineer](https://fleetdm.com/handbook/company/product-groups#changing-of-the-guard).

To provide full-time focus to the role, the on-call engineer is not expected to work on release issues during their on-call assignment.


#### Incident on-call engineer

Engineering Managers are asked to be aware of the [incident on-call engineer rotations](https://fleetdm.com/handbook/company/product-groups#incident-on-call-engineer) and plan estimated capacity for each release cycle accordingly. While there are no incidents most weeks, when they occur the incident on-call responsibilities can sometimes take up a substantial portion of the engineer's time. A full release cycle's capacity should be planned for the engineer, but one week of capacity should be non-urgent issues that can be delayed to the next release cycle if necessary.

Incident on-call engineers are available 24/7 during their one-week shift. They respond only to P0 issues that have an [incident response issue](https://github.com/fleetdm/confidential/issues/new?template=incident-response.md) filed. Notifications are sent via incident.io, triggered by creating an incident response issue.

> If an incident occurs after hours, the engineer's manager should arrange coverage during business hours to allow adequate time for recovery.

Incident on-call engineer rotation, alias assignment, and incident notification are managed through incident.io and reported in the #help-incidents channel.

The incident on-call engineer is responsible for:

- Knowing [the incident on-call rotation](https://fleetdm.com/handbook/company/product-groups#incident-on-call-engineer).
- Completing the [incident.io on-call engineer onboarding steps](https://help.incident.io/articles/3472064049-get-started-as-an-on-call-responder) sent via email when invited to incident.io.
- Confirming incident pages push through Do Not Disturb.
- Assuming the incident lead in incident.io.
- Performing the [incident on-call responsibilities](https://fleetdm.com/handbook/company/product-groups#incident-on-call-responsibilities).


#### Incident response process

All emergency issues designated `P0` require a new [incident response issue](https://github.com/fleetdm/confidential/issues/new?template=incident-response.md). As soon as the issue is created, it will initiate our on-call incident notification process via incident.io.

Populate the title, then create the issue to immediately initiate the incident notification process. Edit the issue to add any additional context while awaiting response.


##### Incident notification path

```mermaid
flowchart TD
    A[Incident response issue created] --> B[Infrastructure on-call]
    B --> C[Incident on-call]
    C --> D[Engineering Managers]
    D --> E[CTO]
```

Incident notifications are sent 24/7/365 via incident.io, triggered by creating an incident response issue. If a notification is unacknowledged after five minutes, it will automatically escalate in the notification path. The process will repeat up to ten times until the incident is acknowledged.

Mitigating the outage may require writing and merging code. The current infrastructure on-call engineer is first line for all reviews and QA required to deploy a hot-fix. If additional code review or engineering support is needed, the responding engineer should escalate to their manager.

> If outside of business hours, the incident on-call engineer is responsible for stabilizing the issue well enough to pick it back up in the morning, and should file P1 issues for any immediate follow-up items. During business hours, the incident on-call engineer triages the incident and coordinates a response across engineering, QA, CS, and infrastructure until the incident has been resolved. See [incident on-call responsibilities](https://fleetdm.com/handbook/company/product-groups#incident-on-call-responsibilities) for details.


#### Perform an incident postmortem

Conduct a postmortem for every service or feature outage and every critical bug, whether in a customer's environment or on fleetdm.com.

1. Copy this [postmortem template](https://docs.google.com/document/d/1Ajp2LfIclWfr4Bm77lnUggkYNQyfjePiWSnBv1b1nwM/edit?usp=sharing) document and pre-populate where possible to make the best use of time.
2. Invite stakeholders. Typically the EM, PM, QA, and engineers involved. If a customer incident, include the CSM.
3. Follow and populate the document topic by topic. Determine the root cause (why it happened), as well as why our controls did not catch it before release.
4. Assign each action item an owner who is responsible for creating an [engineering-initiated story](#create-an-engineering-initiated-story) promptly, labeled `~postmortem-action-item`, and working with their EM to prioritize
5. Share the completed postmortem with [Customer Success](https://fleetdm.com/handbook/customer-success) so they can share it with the affected customer if requested. All postmortems should be written in a state that they can be shared directly with affected customers.

[Example finished document](https://docs.google.com/document/d/1J35KUdhEaayE8Xoytxf6aVVoCXHwk2IPGk2rXHJgRNk/edit?usp=sharing)

> It is the EM of the affected product group's responsibility to conduct the postmortem and make sure action items are prioritized promptly.


### Engineering practices

#### Maintain TUF repo for secure agent updates

Instructions for creating and maintaining a TUF repo are available on our [TUF handbook page](https://fleetdm.com/handbook/engineering/tuf). 


#### Fix flaky Go tests

Sometimes automated tests fail intermittently, causing PRs to become blocked and engineers to become sad and vengeful. Debugging a "flaky" or "rando" test failure typically involves:

- Adding extra logs to the test and/or related code to get more information about the failure.
- Running the test multiple times to reproduce the failure.
- Implementing an attempted fix to the test (or the related code, if there's an actual bug).
- Running the test multiple times to try and verify that the test no longer fails.

To run a test repeatedly, use `go test`'s `-count` flag (for example, `go test -run '^TestName$' -count=50 ./server/service/`).


#### Create and use Architectural Decision Records (ADRs)

Architectural Decision Records (ADRs) document important architectural decisions made along with their context and consequences. They help teams understand why certain technical decisions were made, provide historical context, and ensure knowledge is preserved as the team evolves.

**When to create an ADR:**

Create an ADR when making a significant architectural decision that:

- Has a substantial impact on the system architecture
- Affects multiple components or product groups
- Introduces new technologies or frameworks
- Changes established patterns or approaches
- Requires trade-offs that should be documented
- Would benefit future contributors by explaining the reasoning

Examples include choosing a new technology, changing authentication mechanisms, changing a dependency, or establishing a new pattern for handling specific types of data or workflows.

**How to create an ADR:**

1. Navigate to the `docs/Contributing/adr/` directory in the Fleet repository
2. Copy the `template.md` file to a new file named `NNNN-descriptive-title.md` where:
   - `NNNN` is the next number in sequence (e.g., `0001`, `0002`)
   - `descriptive-title` is a brief, hyphenated description of the decision
3. Fill in the template with your decision details:
   - **Title**: A descriptive title that summarizes the decision
   - **Status**: Start with "Proposed" and update as appropriate (Accepted, Rejected, Deprecated, or Superseded)
   - **Context**: Explain the problem and background that led to this decision
   - **Decision**: Clearly state the decision that was made
   - **Consequences**: Describe the resulting context after applying the decision, including both positive and negative consequences
   - **References**: Include links to related documents or resources
4. Submit a pull request with your new ADR
5. Update the ADR's status after review and discussion

**Updating existing ADRs:**

If a decision is superseded by a new decision:

1. Create a new ADR that references the old one
2. Update the status of the old ADR to "Superseded by [link to new ADR]"

**ADR review process:**

ADRs should be reviewed by:

- The engineering team members most affected by the decision
- At least one engineering manager
- The CTO for significant architectural changes

The goal of the review is to ensure the decision is well-documented, the context is clear, and the consequences are thoroughly considered.


#### Request product group transfer

Product groups are organized by core use case to allow each product group to develop subject matter expertise. Transferring between product groups offers engineers the opportunity to gain experience contributing to other areas of Fleet. To request a product group transfer, notify the Engineering Manager of your [product group](https://fleetdm.com/handbook/company/product-groups#current-product-groups) or the [CTO](#team) to be considered for transfer the next time the requested product group has an available position.


#### Record engineering KPIs

We track the effectiveness of our processes by observing issue throughput and identifying where buildups (and therefore bottlenecks) are occurring.

At the end of each week, the Engineering KPIs are recorded by the engineering output DRI using the [get bug and PR report script](https://github.com/fleetdm/fleet/blob/main/website/scripts/get-bug-and-pr-report.js).


### Infrastructure

#### Edit a DNS record

All Fleet DNS records are managed via Terraform. Submit a PR to the appropriate Terraform file in the [Cloudflare infrastructure directory](https://github.com/fleetdm/confidential/tree/main/infrastructure/cloudflare).


#### Accept new Apple developer account terms

Engineering is responsible for managing third-party accounts required to support engineering infrastructure. We use the official Fleet Apple developer account to notarize installers we generate for Apple devices. Whenever Apple releases new terms of service, we are unable to notarize new packages until the new terms are accepted.

When this occurs, we will begin receiving the following error message when attempting to notarize packages: "You must first sign the relevant contracts online." To resolve this error, follow the steps below.

1. Visit the [Apple developer account login page](https://appleid.apple.com/account?appId=632&returnUrl=https%3A%2F%2Fdeveloper.apple.com%2Fcontact%2F).

2. Log in using the credentials stored in 1Password under "Apple developer account".

3. Contact the GTM Systems Architect to determine which phone number to use for 2FA.

4. Complete the 2FA process to log in.

5. Accept the new terms of service.


#### Renew MDM certificate signing request (CSR) 

The certificate signing request (CSR) certificate expires every year. It needs to be renewed prior to expiring. This is notified to the team by the MDM calendar event [IMPORTANT: Renew MDM CSR certificate](https://calendar.google.com/calendar/u/0/r/eventedit/MmdqNTY4dG9nbWZycnNxbDBzYjQ5dGplM2FfMjAyNDA5MDlUMTczMDAwWiBjXzMyMjM3NjgyZGRlOThlMzI4MjVhNTY1ZDEyZjk0MDEyNmNjMWI0ZDljYjZjNjgyYzQ2MjcxZGY0N2UzNjM5NDZAZw)

Steps to renew the certificate:

1. Visit the [Apple developer account login page](https://developer.apple.com/account).
2. Log in using the credentials stored in 1Password under **Apple developer account**.
3. Verify you are using the **Enterprise** subaccount for Fleet Device Management Inc.
4. Generate a new certificate following the instructions in [MicroMDM](https://github.com/micromdm/micromdm/blob/c7e70b94d0cfc7710e5c92be20d4534d9d5a0640/docs/user-guide/quickstart.md?plain=1#L103-L118).
5. Note: `mdmctl` (a micromdm command for MDM vendors) will generate a `VendorPrivateKey.key` and `VendorCertificateRequest.csr` using an appropriate shared email relay and a passphrase (suggested generation method with pwgen available in brew / apt / yum `pwgen -s 32 -1vcy`)
6. Uploading `VendorCertificateRequest.csr` to Apple you will download a corresponding `mdm.cer` file
7. Convert the downloaded cert to PEM with `openssl x509 -inform DER -outform PEM -in mdm.cer -out server.crt.pem`
8. Update the **Config vars** in [Heroku](https://dashboard.heroku.com/apps/production-fleetdm-website/settings):
* Update `sails_custom__mdmVendorCertPem` with the results from step 7 `server.crt.pem`
* Update `sails_custom__mdmVendorKeyPassphrase` with the passphrase used in step 4
* Update `sails_custom__mdmVendorKeyPem` with `VendorPrivateKey.key` from step 4
9. Store updated values in [Confidential 1Password Vault](https://start.1password.com/open/i?a=N3F7LHAKQ5G3JPFPX234EC4ZDQ&v=lcvkjobeheaqdgnz33ontpuhxq&i=byyfn2knejwh42a2cbc5war5sa&h=fleetdevicemanagement.1password.com)
10. Verify by logging into a normal apple account (not billing@...) and Generate a new Push Certificate following our [setup MDM](https://fleetdm.com/docs/using-fleet/mdm-setup) steps and verify the Expiration date is 1 year from today.
11. Adjust calendar event to be between 2-4 weeks before the next expiration.


### Respond to changes in cryptographic standards

Cryptographic standards change. Standards bodies retire algorithms, platform vendors raise their requirements, and customers bring new compliance needs. Fleet responds the same way each time, so that a new standard becomes a configuration choice instead of a rewrite. The CTO is the DRI for this process.

A run starts when any of these changes a cryptographic requirement that applies to Fleet or its customers:

- A standards body publishes or updates a standard or advisory (for example, NIST or the NSA's CNSA suite).
- Apple, Microsoft, Google, or another platform vendor changes the algorithms its protocols require or accept.
- A customer or prospect brings a cryptographic requirement Fleet doesn't meet.

Each run is one story with a sub-issue for each piece of work. The [first run](https://github.com/fleetdm/confidential/issues/18739) is the example to copy.

When a run starts, follow these steps:

1. **Open a tracking story.** Create a story in the [confidential repo](https://github.com/fleetdm/confidential) with the same sections as the example: goal, context, exposure, work, and definition of done. In the context, name the standard, the dates it sets, and who it applies to. The inventory lists unfixed gaps, so it stays out of the public repo.
2. **Update the cryptographic inventory.** Keep it as a table in the story's exposure section, with one row for every place Fleet uses cryptography: the product, fleetd, Fleet's managed cloud, and the release pipeline. Each row records the algorithm in use today, what the new standard requires, and who controls the choice.
3. **Classify each item.** An item is Fleet-controlled, vendor-controlled (a platform vendor, identity provider, or cloud provider dictates it), or customer-configured.
4. **Offer the approved option.** For Fleet-controlled items, ship a way to opt in to the new standard first. Don't change a default in the same release. File each change as a sub-issue.
5. **Change the defaults.** Move defaults to the new standard after testing against every supported client, with an upgrade path that doesn't require re-enrolling hosts. If a default can't move yet, record why and when to check again.
6. **Write the mitigation plan.** File it as a sub-issue. Give each vendor-controlled item a row: the vendor, the algorithm, an owner, the question sent to the vendor, and a date to check again.
7. **Publish.** Update the cryptographic readiness document in our vendor collateral drive and share with the customer or prospect.
8. **Close the run.** Close the story when every Fleet-controlled item meets the new standard or has a dated plan, and every other item is in the mitigation plan. Book calendar reminders to check open mitigation plan rows on their check-again dates.


### Edit a LinkedIn ad set

Follow these steps to change an ad set in [LinkedIn Campaign Manager](https://www.linkedin.com/campaignmanager/accounts/509911695/campaigns). If one change applies to many ad sets, check every ad set to see if it needs the change. To add or replace ad creative, see [begin or modify an advertising campaign](https://fleetdm.com/handbook/product-marketing#begin-or-modify-an-advertising-campaign).

1. Open the ad set and check whether it already has the change. If it does, move on to the next ad set.
2. Note the target audience size.
3. Under **Saved audiences**, load the ad set's saved audience. A few ad sets, such as some region-specific ones, have no saved audience. For those, skip to step 5.
4. Confirm that the target audience size didn't change. If it did, the ad set and its saved audience no longer match. Find out why before you edit anything, and ask the CEO if you're not sure.
5. Make your edit. Keep the [competitor exclusion list](https://fleetdm.com/handbook/product-marketing#review-competitor-exclusion-list) applied.
6. Save the audience. Skip this step if the ad set has no saved audience.
7. Save and exit the ad set.


### Hiring

#### Interview a developer candidate

Ensure the interview process follows these steps in order. This process must follow [creating a new position](https://fleetdm.com/handbook/company/leadership#creating-a-new-position) through [receiving job applications](https://fleetdm.com/handbook/company/leadership#receiving-job-applications). Once the position is approved manage this process per candidate in a [hiring pipeline](https://drive.google.com/drive/folders/1dLZaor9dQmAxcxyU6prm-MWNd-C-U8_1?usp=drive_link)

The Head of People (HOP) is responsible for outreach to the candidate, for scheduling the candidate for each interview stage, and for moving the candidate through the process, including handing the candidate off to the next stage after each interview. The CTO is responsible for reviewing candidate profiles and allocating them to a product team.

1. **Reach out** (Head of People): Send an email or LinkedIn message introducing yourself. Include the URL for the position, your Calendly URL, and invite the candidate to schedule a 30-minute introduction call.
2. **Schedule HOP interview**: This is the first interview stage. Send the candidate a calendly link for 30m talk with the Head of People @ireedy. Check for any existing non-competes that could impact a candidate’s ability to join Fleet. For the first interview, follow the process documented in [hiring a new team member](https://fleetdm.com/handbook/company/leadership#hiring-a-new-team-member) to create a "Why hire" document that will be used to consolidate interview feedback.
3. **Conduct screening call** (engineering manager): Discuss the requirements of the position with the candidate, and answer any questions they have about Fleet. Look for alignment with [Fleet's values](https://fleetdm.com/handbook/company#values) and technical expertise necessary to meet the requirements of the role.
4. **Deliver technical assessment** (engineering manager): Download the zip of the [code challenge](https://github.com/fleetdm/wordgame) and ask them to complete and send their project back within 5 business days.
5. **Test technical assessment** (engineering manager): Verify the code runs and completes the challenge correctly. Check the code for best practices, good style, and tests that meet our standards.
6. **Schedule technical interview**: Send the candidate a calendly link for 1hr to talk to a Software Engineer on your team where the goal is to understand the technical capabilities of the candidate. An additional Software Engineer can optionally join if available. Share the candidate's project with the Software Engineers and ask them to review in advance so they are prepared with questions about the candidate's code.
7. **Schedule HOPD interview**: Send the candidate a calendly link for 30m talk with the Head of Product Design @noahtalerman.
8. **Schedule CTO interview**: Send the candidate a calendly link for 30m talk with our CTO @lukeheath.

If the candidate passes all of these steps, then continue with scheduling a CEO interview following the process documented in [hiring a new team member](https://fleetdm.com/handbook/company/leadership#hiring-a-new-team-member).


### Releases

The release process (QA Day, release candidates, agent releases, post-release tasks, and related rituals) lives on its own page. See the [Releases handbook page](https://fleetdm.com/handbook/engineering/releases).


### fleetdm.com

Processes for maintaining and releasing changes to fleetdm.com (local testing, dependency triage, browser compatibility checks, and related runbooks) live on their own page. See the [fleetdm.com handbook page](https://fleetdm.com/handbook/engineering/website).


## Runbooks

Step-by-step guides for handling specific situations engineers encounter. Add new runbooks to the [`runbooks/`](https://github.com/fleetdm/fleet/tree/main/handbook/engineering/runbooks) subdirectory and link them here.

- [AI coding tool outage](./runbooks/ai-coding-tool-outage.md): fall back to GitHub Copilot when Claude Code is unavailable.

## Rituals

<rituals :rituals="rituals['handbook/engineering/engineering.rituals.yml']"></rituals>


#### Stubs

The following stubs are included only to make links backward compatible.

##### Provide same-day support for major OS releases

Please see [Validate support for major OS releases](https://fleetdm.com/handbook/engineering/releases#validate-support-for-major-os-releases).

##### Draft an engineering-initiated story

Please see [Create an engineering-initiated story](https://fleetdm.com/handbook/engineering#create-an-engineering-initiated-story).

##### Schedule on-call engineer workload

Please see [On-call engineer](https://fleetdm.com/handbook/engineering#on-call-engineer).

##### Assume on-call engineer alias

Please see [On-call engineer](https://fleetdm.com/handbook/engineering#on-call-engineer).

##### Schedule incident on-call engineer workload

Please see [Incident on-call engineer](https://fleetdm.com/handbook/engineering#incident-on-call-engineer).

##### Assume incident on-call engineer alias

Please see [Incident on-call engineer](https://fleetdm.com/handbook/engineering#incident-on-call-engineer).

##### Participate in QA Day

Please see [Participate in QA Day](https://fleetdm.com/handbook/engineering/releases#participate-in-qa-day).

##### Create a release candidate

Please see [Create a release candidate](https://fleetdm.com/handbook/engineering/releases#create-a-release-candidate).

##### Merge unreleased bug fixes into the release candidate

Please see [Merge unreleased bug fixes into the release candidate](https://fleetdm.com/handbook/engineering/releases#merge-unreleased-bug-fixes-into-the-release-candidate).

##### Request release candidate feature merge exception

Please see [Request release candidate feature merge exception](https://fleetdm.com/handbook/engineering/releases#request-release-candidate-feature-merge-exception).

##### Confirm latest versions of dependencies

Please see [Confirm latest versions of dependencies](https://fleetdm.com/handbook/engineering/releases#confirm-latest-versions-of-dependencies).

##### Indicate your product group is release-ready

Please see [Indicate your product group is release-ready](https://fleetdm.com/handbook/engineering/releases#indicate-your-product-group-is-release-ready).

##### Request Playwright test coverage

Please see [Request Playwright test coverage](https://fleetdm.com/handbook/engineering/releases#request-playwright-test-coverage).

##### Prepare Fleet release

Please see [Prepare Fleet release](https://fleetdm.com/handbook/engineering/releases#prepare-fleet-release).

##### Prepare fleetd agent release

Please see [Prepare fleetd agent release](https://fleetdm.com/handbook/engineering/releases#prepare-fleetd-agent-release).

##### Deploy a new release to dogfood

Please see [Deploy a new release to dogfood](https://fleetdm.com/handbook/engineering/releases#deploy-a-new-release-to-dogfood).

##### Conclude current milestone

Please see [Conclude current milestone](https://fleetdm.com/handbook/engineering/releases#conclude-current-milestone).

##### Update the Fleet releases calendar

Please see [Update the Fleet releases calendar](https://fleetdm.com/handbook/engineering/releases#update-the-fleet-releases-calendar).

##### Discuss release dates

Please see [Discuss release dates](https://fleetdm.com/handbook/engineering/releases#discuss-release-dates).

##### Handle process exceptions for non-released code

Please see [Handle process exceptions for non-released code](https://fleetdm.com/handbook/engineering/releases#handle-process-exceptions-for-non-released-code).

##### Run Fleet locally for QA purposes

Please see [Run Fleet locally for QA purposes](https://fleetdm.com/handbook/engineering/releases#run-fleet-locally-for-qa-purposes).

##### QA a change to fleetdm.com

Please see [QA a change to fleetdm.com](https://fleetdm.com/handbook/engineering/website#qa-a-change-to-fleetdm-com).

##### Test fleetdm.com locally

Please see [Test fleetdm.com locally](https://fleetdm.com/handbook/engineering/website#test-fleetdm-com-locally).

##### Check production dependencies of fleetdm.com

Please see [Check production dependencies of fleetdm.com](https://fleetdm.com/handbook/engineering/website#check-production-dependencies-of-fleetdm-com).

##### Triage and address vulnerabilities in the `website/` code base

Please see [Triage and address vulnerabilities in the `website/` code base](https://fleetdm.com/handbook/engineering/website#triage-and-address-vulnerabilities-in-the-website-code-base).

##### Respond to a 5xx error on fleetdm.com

Please see [Respond to a 5xx error on fleetdm.com](https://fleetdm.com/handbook/engineering/website#respond-to-a-5xx-error-on-fleetdm-com).

##### Check browser compatibility for fleetdm.com

Please see [Check browser compatibility for fleetdm.com](https://fleetdm.com/handbook/engineering/website#check-browser-compatibility-for-fleetdm-com).

##### Check for new versions of osquery schema

Please see [Check for new versions of osquery schema](https://fleetdm.com/handbook/engineering/website#check-for-new-versions-of-osquery-schema).

##### Restart Algolia manually

Please see [Restart Algolia manually](https://fleetdm.com/handbook/engineering/website#restart-algolia-manually).

##### Change the "Integrations admin" Salesforce account password

Please see [Change the "Integrations admin" Salesforce account password](https://fleetdm.com/handbook/engineering/website#change-the-integrations-admin-salesforce-account-password).

##### Re-run the "Deploy Fleet Website" action

Please see [Re-run the "Deploy Fleet Website" action](https://fleetdm.com/handbook/engineering/website#re-run-the-deploy-fleet-website-action).

##### Review a community pull request

Please see [Review a community pull request](https://fleetdm.com/handbook/company/product-groups#review-a-community-pull-request).

##### Enable merge commits to allow large features branches with multiple contributors to retain git history

Please see [Enable merge commits for large feature branches](https://fleetdm.com/docs/contributing/committing-changes#enable-merge-commits-for-large-feature-branches).


<meta name="maintainedBy" value="lukeheath">
<meta name="title" value="🚀 Engineering">
