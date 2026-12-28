---
name: 🎟  Story
about: Specify an iterative change to the Fleet product.  (e.g. "As a user, I want to sign in with SSO.")
title: ''
labels: 'story'
assignees: ''

---

<!-- **This issue's remaining effort can be completed in ≤1 sprint.  It will be valuable even if nothing else ships.**
It is [planned and ready](https://fleetdm.com/handbook/company/development-groups#making-changes) to implement.  It is on the proper kanban board. -->


## Goal

| User story  |
|:---------------------------------------------------------------------------|
| As a _________________________________________,
| I want to _________________________________________
| so that I can _________________________________________.

## Changes

### Product
- [ ] UI changes: TODO <!-- Insert the link to the relevant Figma "Ready" page. If there are substantial UI changes at one of Fleet's breakpoints (480, 768, 1024, 1280, and 1440px), make sure wireframes show the UI at the relevant breakpoint(s). Put "No changes" if there are no changes to the user interface. -->
- [ ] CLI (fleetctl) usage changes: TODO <!-- Insert the link to the relevant Figma cover page. Put "No changes" if there are no changes to the CLI. -->
- [ ] YAML changes: TODO <!-- Specify changes in the YAML files doc page as a PR to the reference docs release branch following the guidelines in the handbook here: https://fleetdm.com/handbook/product-design#drafting Put "No changes" if there are no changes necessary. -->
- [ ] REST API changes: TODO <!-- Specify changes as a PR to reference docs release branch following the guidelines in the handbook here: https://fleetdm.com/handbook/product-design#drafting Put "No changes" if there are no changes necessary. Move this item to the engineering list below if engineering will design the API changes. -->
- [ ] Fleet's agent (fleetd) and Fleet Desktop changes: TODO <!-- Specify changes to fleetd and Fleet Desktop. If the change requires a new Fleet (server) version, consider specifying to only enable this change in new Fleet versions. If there are new tables, specify changes in the schema/ folder as a PR to the reference docs release branch following the guidelines in the handbook here: https://fleetdm.com/handbook/product-design#drafting Put "No changes" if there are no changes necessary. -->
- [ ] Fleet server configuration changes: TODO <!-- Specify changes in the Fleet server configuration doc page as a PR to reference docs release branch following the guidelines in the handbook here: https://fleetdm.com/handbook/product-design#drafting File a :help-customers request and assign the SVP of Customer Success. Up to Customer Success to device if any changes to cloud environments is needed. Put "No changes" if there are no changes necessary. -->
- [ ] Exposed, public API endpoint changes: TODO <!-- Specify changes in the "Which API endpoints to expose to the public internet?" guide as a PR to reference docs release branch following the guidelines in the handbook here: https://fleetdm.com/handbook/product-design#drafting File a :help-customers request and assign the SVP of Customer Success. Up to Customer Success to device if any changes to cloud environments is needed.  Put "No changes" if there are no changes necessary. -->
- [ ] fleetdm.com changes: TODO <!-- Does this story include changes to fleetdm.com? (e.g. new API endpoints) If yes, create a blank subtask with the #g-website label, assign @eashaw, and add @eashaw and @lukeheath to the next design review meeting. fleetdm.com changes are up to @eashaw -->
- [ ] GitOps mode UI changes: TODO <!-- Specify UI changes for read-only GitOps mode. Put "No changes" if there are no changes necessary. -->
- [ ] GitOps generation changes: TODO <!-- Specify changes to results from the fleetctl generate-gitops command. Put "No changes" if there are no changes necessary. -->
- [ ] Activity changes: TODO <!-- Specify the display name that will appear on the dashboard ("type" filter) and changes to the Audit log page in the contributor docs as a PR to reference docs release branch following the guidelines in the handbook here: https://fleetdm.com/handbook/product-design#drafting Put "No changes" if there are no changes necessary. -->
- [ ] Permissions changes: TODO <!-- Specify changes in the permissions doc page here: https://fleetdm.com/docs/using-fleet/manage-access as a PR to the reference docs release branch. For each new or changed permission, also specify which roles have access by adding or updating role bubbles (e.g. ((Admin)), ((Maintainer)), ((GitOps)), ((Technician)), ((Observer+)), ((Observer))) in the REST API docs (https://fleetdm.com/docs/api/rest-api) in the same PR. Put "No changes" if there are no permissions changes. -->
- [ ] Changes to paid features or tiers: TODO  <!-- Specify changes in pricing-features-table.yml as a PR to reference docs release branch. Specify "Fleet Free" and/or "Fleet Premium" if there are no changes to the pricing page necessary. -->
- [ ] My device and fleetdm.com/better changes: TODO <!-- If there are changes to the personal information Fleet can see on end user workstations, make sure wireframes include changes to the My device page. Also, specify changes as a PR to the fleetdm.com/better (aka Transparency page). Put "No changes" if there are no changes necessary. -->
- [ ] Usage statistics: TODO <!-- Specify changes in the Fleet usage statistics guide as a PR to reference docs release branch. Put "No changes" if there are no changes necessary. -->
- [ ] Compatibility: TODO <!-- If there are there are any breaking changes, outside of a major release, notify the Manager of Customer Support and Solutions Architecture. Put "No changes" if there are no changes necessary. -->
- [ ] Other reference documentation changes: TODO <!-- Any other reference doc changes? Specify changes as a PR to reference docs release branch. Put "No changes" if there are no changes necessary. -->
- [ ] First draft of test plan added
- [ ] Once shipped, requester has been notified
- [ ] Once shipped, dogfooding issue has been filed <!-- During confirm and celebrate, dogfood it yourself if it takes 15 minutes or less. Otherwise, file a dogfood issue. -->

### Engineering
- [ ] Test plan is finalized
- [ ] Contributor API changes: TODO <!-- Specify changes in the the Contributor API doc page as a PR to reference docs release branch following the guidelines in the handbook here: https://fleetdm.com/handbook/product-design#drafting Put "No changes" if there are no changes necessary. -->
- [ ] API-only user permissions: TODO <!-- For each new REST API endpoint, add it to server/api_endpoints/api_endpoints.yml in the implementation PR to main, with a display_name that matches the endpoint's heading in the REST API docs. This lets admins grant the endpoint to API-only users. Put "No changes" if there are no new endpoints. -->
- [ ] Feature guide changes: TODO <!-- Specify if a new feature guide is required at fleetdm.com/guides, or if a previous guide should be updated to reflect feature changes. -->
- [ ] Database schema migrations: TODO <!-- Specify what changes to the database schema are required. (This will be used to change migration scripts accordingly.) Remove this checkbox if there are no changes necessary. -->
- [ ] Load testing: TODO <!-- List how this story could change Fleet's load (e.g. new queries on large tables, more frequent agent check-ins, a new cron job, MDM commands sent to every host). Remove this checkbox if there are none. -->
- [ ] Pre-QA load test: TODO <!-- If the load concerns above could measurably change Fleet's load profile, an engineer must run an AWS load test (https://github.com/fleetdm/fleet/tree/main/infrastructure/loadtesting/terraform) and report the results before moving this story to "Awaiting QA". Create a subtask for this with the load-test instructions: how many hosts, which platforms, and which actions to run at scale (e.g. "deploy 10 configuration profiles to 50k macOS hosts"). Link the subtask here. Remove this checkbox if no load test is needed before QA. -->
- [ ] Load testing/osquery-perf improvements: TODO <!-- List, or link a subtask for, any osquery-perf or load test environment changes required to comprehensively load test this story if load testing is needed. -->

> ℹ️  Please read this issue carefully and understand it.  Pay [special attention](https://fleetdm.com/handbook/company/development-groups#developing-from-wireframes) to UI wireframes, especially "dev notes".

### Risk assessment

- Requires testing in a hosted environment: TODO <!-- User story has features that require testing in a hosted environment. Otherwise, remove this item. -->
- Requires load testing: TODO <!-- User story has performance implications that require load testing. Otherwise, remove this item. -->
- Risk level: Low / High TODO <!-- Choose one. Consider: Does this change come with performance risks?  Any risk of accidental log spew? Any particular regressions to watch out for?  Any potential compatibility issues, even if it's not technically a breaking change? -->
- Risk description: TODO <!-- If the risk level is high, explain why. If low, remove. -->

### Test plan
<!-- Add detailed manual testing steps for all affected user roles. -->
> Make sure to go through [the list](https://github.com/fleetdm/fleet/blob/main/docs/Contributing/guides/ui/design-qa-considerations.md) and consider all events that might be related to this story, so we catch edge cases earlier.

#### Core flow
<!-- Product TO DO -->
- TODO

#### Edge cases
<!-- QA TO DO: replace the TODO with story-specific edge cases (invalid input, boundary conditions, missing config, deleted/modified related objects). -->
- TODO

<!-- 💡 Suggested checks below — un-comment any section that applies to this story, then fill it in.

#### UI
- [ ] Verify that all UI changes specified in the Figma wireframes are correctly implemented
- [ ] Verify expected UI states (loading, empty, error states if applicable)
- [ ] Verify the UI at Fleet's breakpoints (480, 768, 1024, 1280, 1440px) — no clipped controls, no horizontal scroll, no overlapping text

#### API
- [ ] Test all API endpoints added or modified in the **API changes** section of this issue
- [ ] Verify any new API endpoints appear in the list when adding an API-only user. The API endpoints display name, method, and path is the same as listed in the API reference docs
- [ ] Verify error handling for invalid inputs where applicable
- [ ] Verify that the new endpoints are available for granular API assignment during API-only user creation

#### GitOps (generate + run)
- [ ] Configure the feature through the UI and run `fleetctl generate-gitops`
- [ ] Confirm the generated `.yml` includes the expected fields (compare with YAML changes in the Product section)
- [ ] Modify the generated `.yml` and run `fleetctl gitops`
- [ ] Confirm the configuration updates correctly in Fleet
- [ ] Enable GitOps mode and verify the feature behaves correctly
- [ ] Create a new fleet and apply the feature for the first time together with the fleet creation

#### Permissions
- [ ] Verify role restrictions are applied correctly for **global roles** (admin, maintainer, observer, observer+, GitOps)
- [ ] Verify role restrictions are applied correctly for **fleet-level roles**

#### Premium gating (if this is a premium-only feature)
- [ ] Verify the feature is blocked on Fleet Free in the **frontend** (UI hidden/disabled with appropriate messaging)
- [ ] Verify the feature is blocked on Fleet Free in the **backend** (API returns the expected error, not just hidden in the UI)

#### Upgrade / data migration
- [ ] Verify behavior on a server upgraded from a prior version (not just a fresh install)
- [ ] Verify existing data is migrated/handled correctly

#### Feature in isolation (MDM / platform independence)
- [ ] Verify the feature works on a fully configured server (all MDM platforms enabled)
- [ ] Verify the feature works in isolation — e.g. Apple MDM **off**, Windows-only, Linux-only, or Android-only deployments as applicable

#### Identity provider (IdP)
- [ ] Verify behavior when the end user is deprovisioned or removed from the IdP
- [ ] Verify behavior when the end user's IdP group membership changes
- [ ] Verify identities that differ only by capitalization are treated as one (no duplicate user or host record)
- [ ] Verify the feature still works after a certificate or token renewal
- [ ] Verify the feature on a host that re-enrolls with an IdP identity already attached

#### Host re-enrollment
- [ ] Verify the feature on a host that enrolls, is wiped, and enrolls again
- [ ] Verify whether host state (identity, labels, encryption key, setup experience status) is correctly kept or reset

-->

#### Supplemental testing

<!-- Mid-cycle testing checks. Added by QA after the issue was moved to Awaiting QA -->

### Testing notes
<!-- Any additional testing notes relevant to this story or tools required for testing. -->

### Confirmation
<!-- The engineer responsible for implementing this user story completes the test plan before moving to the "Awaiting QA" column. -->

1. [ ] Engineer: Added comment to user story confirming successful completion of test plan (include any special setup, test data, or configuration used during development/testing if applicable).
2. [ ] QA: Added comment to user story confirming successful completion of test plan.
3. [ ] QA: Determined whether this story needs Playwright automation.
   - Needs automation: Yes / No
   - If yes, filed a follow-up issue in the :help-qa project with status "Needs automation": <!-- link -->

