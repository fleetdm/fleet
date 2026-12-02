# Fleet 5.0.0 | AI configuration profile builder, AI sessions on hosts, Windows reset, and more...

<!-- <div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/TODO" title="0" allowfullscreen></iframe>
</div> -->

Fleet 5.0.0 is now available. See the complete [changelog](https://github.com/fleetdm/fleet/releases/tag/fleet-v5.0.0) or read on for highlights. For upgrade instructions, visit the [upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs. 

Fleet 5 includes breaking changes. Please review [Upgrade to Fleet 5](https://fleetdm.com/guides/upgrade-to-fleet-5) before you upgrade.

## Highlights

- [AI-native configuration profile builder](#ai-native-configuration-profile-builder)
- [AI sessions on the host details page](#ai-sessions-on-the-host-details-page)
- [Consistent names across the API and YAML, including fleets](#consistent-names-across-the-api-and-yaml-including-fleets)
- [Omitted GitOps settings reset to defaults](#omitted-gitops-settings-reset-to-defaults)
- [Windows reset for repurposing](#windows-reset-for-repurposing)
- [Lock Android hosts by resetting the PIN](#lock-android-hosts-by-resetting-the-pin)
- [Go toolchain vulnerabilities from the Go vulnerability database](#go-toolchain-vulnerabilities-from-the-go-vulnerability-database)
- [GitOps role in Fleet Free](#gitops-role-in-fleet-free)

### AI-native configuration profile builder

IT admins can now describe the configuration profile they want in plain English and have Fleet create it. This replaces writing Apple and Windows profiles by hand or building them in a third-party tool.

Go to the **Add configuration profile** page and enter a prompt. To turn AI features off, set `server_settings.ai_features_disabled` to `true` in GitOps. See [AI in Fleet](https://fleetdm.com/articles/ai-in-fleet).

Learn more: TODO

GitHub issue: [#51813](https://github.com/fleetdm/fleet/issues/51813)

### AI sessions on the host details page

Security engineers can now see a host's AI sessions from the last 30 days, including token usage for each session. When you investigate suspicious activity on a host, you can see what AI tools were doing there.

Open a host's details page to see its AI sessions.

Learn more: TODO

GitHub issue: [#51825](https://github.com/fleetdm/fleet/issues/51825)

### Consistent names across the API and YAML, including fleets

IT admins who automate with Fleet's API and GitOps now get consistent names. The `teams` endpoints and `team_id` parameters are now `fleets` and `fleet_id`, and the old names return an error that links to the upgrade guide. Other removed or renamed endpoints, parameters, and YAML keys are listed in the guide, along with what to change.

Fleet 4 already supports the `/fleets` endpoints and `fleet_id`, so you can switch before you upgrade.

Learn how in the [Upgrade to Fleet 5 guide](https://fleetdm.com/guides/upgrade-to-fleet-5#farewell-teams).

GitHub issue: [#52795](https://github.com/fleetdm/fleet/issues/52795)

### Omitted GitOps settings reset to defaults

IT admins who manage Fleet with GitOps now get the same behavior for every omitted setting. If a setting isn't in your YAML, Fleet resets it to its default on the next GitOps run. Before, some settings kept their current value.

If you self-host Fleet and your YAML doesn't include `smtp_settings`, your first GitOps run with Fleet 5 deletes the SMTP settings. Add `smtp_settings` to your YAML before you upgrade.

Learn more in the [Upgrade to Fleet 5 guide](https://fleetdm.com/guides/upgrade-to-fleet-5#omitted-settings-reset-to-defaults) and the [GitOps YAML reference](https://fleetdm.com/docs/configuration/yaml-files).

GitHub issue: [#53899](https://github.com/fleetdm/fleet/issues/53899)

### Windows reset for repurposing

IT admins can now choose whether to wipe a Windows host for a lost device or reset it to repurpose it for another end user. A wipe can't be interrupted, which matters for lost devices. A reset can be interrupted, for example if the end user shuts down the laptop, and lets you reissue a device without reimaging it.

Use the wipe and reset actions in the Fleet UI, run `fleetctl mdm reset --host $HOST_IDENTIFIER`, or call `POST /api/v1/fleet/hosts/:id/reset`. The `windows` parameter on `POST /api/v1/fleet/hosts/:id/wipe` is removed.

Learn more in the [lock and wipe hosts guide](https://fleetdm.com/guides/lock-wipe-hosts) and the [Upgrade to Fleet 5 guide](https://fleetdm.com/guides/upgrade-to-fleet-5#windows-wipe-options-moved).

GitHub issue: [#55003](https://github.com/fleetdm/fleet/issues/55003)

### Lock Android hosts by resetting the PIN

IT admins can now lock end users out of company-owned and BYOD Android hosts during offboarding without wiping the device, for example to preserve data during a legal hold. Lock now resets the PIN to a random six-digit PIN and locks the host.

To get the PIN, unlock the host in the Fleet UI, run `fleetctl mdm unlock --host=<host>`, or call `POST /api/v1/fleet/hosts/:id/unlock`.

Learn more in the [lock and wipe hosts guide](https://fleetdm.com/guides/lock-wipe-hosts) and the [Upgrade to Fleet 5 guide](https://fleetdm.com/guides/upgrade-to-fleet-5#android-lock-resets-the-pin).

GitHub issue: [#49909](https://github.com/fleetdm/fleet/issues/49909)

### Go toolchain vulnerabilities from the Go vulnerability database

IT and security admins now get accurate vulnerabilities for the Go toolchains installed on their hosts. Fleet uses the Go vulnerability database instead of matching software names against NVD. This removes false positives, like the Homebrew `go` formula matching an unrelated library, and adds results for Windows Go installs, which had none. Each CVE shows the Go version that fixes it as **Resolved in**.

Learn more in the [vulnerability processing guide](https://fleetdm.com/guides/vulnerability-processing).

GitHub issue: [#58996](https://github.com/fleetdm/fleet/issues/58996)

### GitOps role in Fleet Free

IT admins who use Fleet Free can now assign the GitOps role to an API-only user. You can follow the best practice of running GitOps with a least-privilege account without Fleet Premium. Fleet-level roles still need Fleet Premium.

Learn more in the [role-based access guide](https://fleetdm.com/guides/role-based-access).

GitHub issue: [#53789](https://github.com/fleetdm/fleet/issues/53789)

## Changes

TODO

## Ready to upgrade?

Visit our [Upgrade guide](https://fleetdm.com/docs/deploying/upgrading-fleet) in the Fleet docs to update to Fleet 5.0.0.

<meta name="category" value="releases">
<meta name="authorFullName" value="Luke Heath">
<meta name="authorGitHubUsername" value="lukeheath">
<meta name="publishedOn" value="2026-12-07">
<meta name="articleTitle" value="Fleet 5.0.0 | AI configuration profile builder, AI sessions on hosts, Windows reset, and more...">
<meta name="articleImageUrl" value="../website/assets/images/articles/fleet-5.0.0-1600x900@2x.png">
