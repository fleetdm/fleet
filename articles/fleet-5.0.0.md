# Fleet 5.0.0 | Fleet's AI skill, AI-native configuration profile builder, AI governance, and more...

<!-- <div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/TODO" title="0" allowfullscreen></iframe>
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

- CIS Benchmark policies are now free and live in [`docs/solutions/cis/`](https://github.com/fleetdm/fleet/tree/main/docs/solutions/cis), updated to the latest CIS benchmarks. macOS 26 is added, and macOS 13 and 14 are removed. Some policy names changed to match the new CIS wording. If your GitOps repo has copies of these policies, renamed policies are deleted and recreated, and start with no results, when you copy in the new files. Run `fleetctl gitops --dry-run` first to see which policies change.

TODO

## Ready to upgrade?

Visit our [Upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs to update to Fleet 5.0.0.

<meta name="category" value="releases">
<meta name="authorFullName" value="Luke Heath">
<meta name="authorGitHubUsername" value="lukeheath">
<meta name="publishedOn" value="2026-12-07">
<meta name="articleTitle" value="Fleet 5.0.0 | Fleet's AI skill, AI-native configuration profile builder, AI governance, and more...">
<meta name="articleImageUrl" value="../website/assets/images/articles/fleet-5.0.0-1600x900@2x.png">
