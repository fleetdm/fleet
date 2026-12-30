# Labels

In Fleet, labels organize hosts into groups you can target with [software](https://fleetdm.com/guides/deploy-software-packages), [policies](https://fleetdm.com/securing/what-are-fleet-policies), [reports](https://fleetdm.com/guides/queries), and [configuration profiles](https://fleetdm.com/guides/custom-os-settings). You can also use labels to filter the hosts view.

> We recommend labels, rather than separate fleets, as your primary way to target these features.

## Label types

- **Dynamic:** Query-based; auto-applied to any host returning a result for the label's SQL query. Optionally restrict to a platform (`darwin`, `windows`, `linux`). The `linux` option matches hosts on any Linux distribution.
- **Manual:** Applied to an explicit list of hosts, specified by `hardware_serial`, `uuid`, or Fleet host ID. Useful for one-off groupings (e.g., a pilot group).
- **Host vitals:** Auto-applied to hosts matching a single host vital's value (exact match only). Supported criteria: `end_user_idp_group`, `end_user_idp_department`, and `end_user_idp_custom_attribute` (with `idp_custom_attribute` set to the attribute's name, like `costCenter`), which require a connected IdP (Okta, Microsoft Entra ID, Google Workspace, authentik, or any SCIM provider; see [Foreign host vitals](https://fleetdm.com/guides/foreign-vitals-map-idp-users-to-hosts)), or any [custom host vital](https://fleetdm.com/guides/custom-host-vitals) you've defined.

> To change a dynamic label's query/platform or a host vitals label's criteria in the UI, you must delete and re-create it.

## Targeting with labels

Labels can target or exclude hosts using one scoping mode per item. Configuration profiles support "Include any" or "Include all", optionally combined with "Exclude any":

| Scope | Behavior | Available for |
| --- | --- | --- |
| **Include any** | Targets hosts with **any** of the labels | Software, policies, reports, configuration profiles |
| **Include all** | Targets hosts with **all** of the labels | Software, policies, reports, configuration profiles |
| **Exclude any** | Excludes hosts with **any** of the labels | Software, policies, configuration profiles |

## Label scope: global vs. fleet

A label's scope is set based on where it's created, not by its name:

- **Global:** Available across all fleets. Created by a global user in the UI, or defined in `default.yml`.
- **Fleet:** (Fleet Premium) Scoped to a single fleet and visible only alongside global labels for that fleet. Defined in that fleet's `fleets/fleet-name.yml`. Defining a label here scopes it to the fleet; it does **not** become global.

> **Tip:** A label's name must be unique among the labels a fleet can see: its own labels and global labels. Labels on different fleets can share a name, but a global label can't share a name with any fleet's label. If multiple teams manage labels independently, prefix them to avoid collisions—either **by owner/fleet** (e.g. `[Workstations] Kiosk`, `ws-kiosk`) or by **centralizing all labels** in one place (e.g. a `labels/` directory referenced from `default.yml`) as the single source of truth, so collisions surface in a single PR.

## Managing labels

To add or edit a label in Fleet, select the avatar on the right side of the top navigation and select **Labels**.

You can also manage labels via [Fleet's API](https://fleetdm.com/docs/rest-api/rest-api#labels) or [best practice GitOps](https://fleetdm.com/docs/configuration/yaml-files#labels).

## Target configuration profiles with labels

_Available in Fleet Premium._

You can use labels to control which hosts receive a [configuration profile](https://fleetdm.com/guides/custom-os-settings). Fleet supports three targeting options:

- **Include all**: Only hosts that have **all** specified labels receive the profile (`labels_include_all`).
- **Include any**: Hosts that have **any** of the specified labels receive the profile (`labels_include_any`).
- **Exclude any**: Hosts that have **any** of the specified labels are excluded from receiving the profile (`labels_exclude_any`).

### Combining include and exclude

You can combine `labels_exclude_any` with either `labels_include_all` or `labels_include_any` on the same profile. This lets you include a broad set of hosts and then carve out exceptions without writing a complex label query.

> `labels_include_all` and `labels_include_any` cannot be combined with each other on the same profile.

For example, to deliver a profile to all hosts in the "Engineering" or "Product" labels but skip hosts in the "Macs on Sequoia" label:

```yaml
controls:
  apple_settings:
    configuration_profiles:
      - path: ../lib/macos-profile.mobileconfig
        labels_include_any:
          - Engineering
          - Product
        labels_exclude_any:
          - Macs on Sequoia
```

Or, to deliver a profile only to hosts that have **both** the "Sonoma" and "Managed" labels while excluding hosts labeled "Contractors":

```yaml
controls:
  apple_settings:
    configuration_profiles:
      - path: ../lib/macos-profile.mobileconfig
        labels_include_all:
          - Sonoma
          - Managed
        labels_exclude_any:
          - Contractors
```

If no label targeting is specified, the profile is delivered to all hosts on the specified platform.

You can also set label targets through the Fleet UI when adding or editing a configuration profile under **Controls > OS settings > Configuration profiles**, or via the [REST API](https://fleetdm.com/docs/rest-api/rest-api#create-configuration-profile).



<meta name="articleTitle" value="Labels in Fleet">
<meta name="authorFullName" value="Noah Talerman">
<meta name="authorGitHubUsername" value="noahtalerman">
<meta name="category" value="guides">
<meta name="publishedOn" value="2025-10-24">
<meta name="articleImageUrl" value="../website/assets/images/articles/managing-labels-in-fleet-1600x900@2x.png">
<meta name="description" value="Using labels in the Fleet">
