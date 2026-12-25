# Custom host vitals

Custom host vitals let you define your own host fields, set a value for each host, and reference those values as variables (prefixed with `$FLEET_HOST_VITAL_`) in [scripts](https://fleetdm.com/guides/scripts), [configuration profiles](https://fleetdm.com/guides/custom-os-settings), and more. To see everywhere you can use them, see [Where variables work](https://fleetdm.com/guides/fleet-variables#where-variables-work). You can also use a custom host vital's value to target hosts with a [Host vitals label](https://fleetdm.com/guides/managing-labels-in-fleet).

Unlike [custom variables](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles) (`$FLEET_SECRET_*`), which hold a single value shared across all hosts, a custom host vital can hold a **different value per host**. For example, an "Asset tag" vital can resolve to a different asset tag on every device. Custom host vital values are **not** hidden in the UI or API — don't use them for secrets.

## Prerequisites

- A global admin or maintainer role to add, edit, or delete custom host vitals.
- A Fleet API token if you'll set host values via the API.

## Add custom host vitals

Each custom host vital has a unique name and is referenced by a variable in the format `$FLEET_HOST_VITAL_<id>` (or `${FLEET_HOST_VITAL_<id>}`), where `<id>` is the vital's ID. You can copy the exact variable from the **Variable** column of the Custom host vitals table.

Custom host vitals are global: you can reference them in scripts and profiles, or use them as label criteria, across all fleets.

> **Warning:** Custom host vital values are not masked in the Fleet UI, API, or script results. Use [custom variables](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles) (`$FLEET_SECRET_*`) for sensitive values.

### UI

To add a custom host vital, go to **Controls > Variables > Custom host vitals** and click **Add vital**. Give it a name. This becomes the vital's label on the host details page:

![Add a custom host vital](../website/assets/images/articles/custom-host-vitals-tab-add-vital-modal-1509x716@2x.png)

The new vital appears in the table. Copy its variable (for example, `$FLEET_HOST_VITAL_21`) from the **Variable** column to reference it in scripts and profiles, and use the pencil and trash icons to rename or delete it:

![Custom host vital added to the table](../website/assets/images/articles/custom-host-vitals-tab-vital-added-1503x576@2x.png)

### GitOps

Custom host vitals are global and are specified inline in your `default.yml` file. Each entry's `name` must be unique across all custom host vitals:

```yaml
custom_host_vitals:
  - name: Asset tag
  - name: Function
  - name: ITAM device ID
```

Custom host vitals removed from `default.yml` are deleted on the next GitOps run.

> **Warning:** A custom host vital can't be deleted while it's referenced by a script, software install script, setup experience script, configuration profile, managed app configuration, host name template, or Host vitals label. Edit or delete the reference first, then delete the vital (or remove it from `default.yml`).

## Set a host's value

A custom host vital starts with no value on each host. Until a value is set for a host, sending a script or profile that references the vital to that host will fail.

Global admins and maintainers can set a value on any host; fleet admins and maintainers can set values for hosts in their fleets.

### UI

Each custom host vital appears in a host's **Details > Vitals**, showing `---` until a value is set:

![Custom host vital on the host details page before a value is set](../website/assets/images/articles/custom-host-vitals-host-details-empty-1512x645@2x.png)

Click the pencil (edit) icon next to the vital, enter a value, and click **Save**:

![Edit host vital modal](../website/assets/images/articles/custom-host-vitals-edit-host-vital-modal-852x550@2x.png)

The value now shows in the host's vitals, and the change is recorded in the host's activity:

![Custom host vital value set, with the change recorded in host activity](../website/assets/images/articles/custom-host-vitals-host-details-value-set-735x720@2x.png)

### API

Set a host's value with the [Fleet API](https://fleetdm.com/docs/rest-api/rest-api#update-hosts-custom-host-vital-value). This is useful for syncing values from an external system of record (for example, an asset management tool):

```sh
curl -X PUT https://<your-fleet-url>/api/v1/fleet/hosts/<host_id>/custom_host_vitals/<id> \
  -H "Authorization: Bearer <your-api-token>" \
  -H "Content-Type: application/json" \
  -d '{"value": "C02XL0Zerato"}'
```

## Reference a custom host vital

Reference the vital by its variable, for example in a script or configuration profile. To see everywhere you can use it, go to [Where variables work](https://fleetdm.com/guides/fleet-variables#where-variables-work). When Fleet sends the script, profile, or other item to a host, it replaces `$FLEET_HOST_VITAL_<id>` with that host's value.

For example, a configuration profile that writes the host's asset tag (defined as `$FLEET_HOST_VITAL_1`):

```xml
<key>PayloadContent</key>
<string>$FLEET_HOST_VITAL_1</string>
```

When a host's value changes, Fleet automatically resends the Apple (macOS, iOS, iPadOS), Windows, and Android configuration profiles that reference the vital, so each device receives its updated value.

You can also reference a custom host vital in an iOS, iPadOS, tvOS, or Android app's [managed configuration](https://fleetdm.com/guides/install-app-store-apps#managed-configuration). When a host's value changes, Fleet automatically resends the app's configuration to that host. In-house (`.ipa`) apps aren't resent. They get the new value the next time they're installed.

A custom host vital can also be referenced in a host name template (Fleet Premium), for example `WS-$FLEET_HOST_VITAL_1`. When a host's value changes, Fleet automatically re-applies its resolved name.

In scripts, Fleet passes the host's value exactly as set, even if it contains `$`, quotes, or backticks. A few rules apply:

- Shell scripts don't fill in the vital inside single quotes or a quoted heredoc (`<<'EOF'`). Use double quotes, for example `echo "Asset tag: $FLEET_HOST_VITAL_1"`.
- Python scripts fill in the vital inside string literals, but not inside raw (`r"..."`) or bytes (`b"..."`) literals.
- If the host has no value for a vital the script uses, the script fails and the result names the missing vital. Set the host's value, then run the script again.

> **Caveats:**
> - Custom host vital values are **not** masked in the Fleet UI, API, or script results. Use [custom variables](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles) (`$FLEET_SECRET_*`) for sensitive values.
> - A custom host vital **can't be deleted while it's referenced** by a script, software install script, setup experience script, configuration profile, managed app configuration, host name template, or Host vitals label. Edit or delete the reference first, then delete the vital.
> - Referencing a `$FLEET_HOST_VITAL_<id>` that doesn't exist (for example, a typo like `$FLEET_HOST_VITAL_asset_tag`) is rejected when the script, profile, managed app configuration, or host name template is saved.
> - Custom host vitals can't be used in certificate authority (SCEP/ACME/DigiCert) payloads; those fields accept [built-in variables](https://fleetdm.com/guides/fleet-variables) only.

## Filter hosts by a custom host vital

Instead of writing a custom host vital into a dynamic label's SQL query, you can create a **Host vitals** label that matches hosts by the vital's value directly. See [Labels in Fleet](https://fleetdm.com/guides/managing-labels-in-fleet) for the full list of label types and how they're scoped.

> **Note:** Host vitals labels only support an exact match (`is equal to`) today. To match a pattern instead (for example, every asset tag starting with a prefix), use a dynamic label's SQL query.

### UI

To create one, select the avatar on the right side of the top navigation, select **Labels**, then click **Add label**. Choose **Host vitals** as the label type, select your custom host vital from the **Label criteria** dropdown, and enter the value it must equal. Give the label a name and click **Save**.

To change a Host vitals label's criteria, delete and recreate the label. Fleet doesn't currently support editing Host vitals criteria in place.

### GitOps

Set `label_membership_type` to `host_vitals`, and set `criteria.vital` to `custom_host_vital` with `criteria.custom_host_vital_id` set to the vital's ID:

```yaml
labels:
  - name: Point of sale terminals
    description: Hosts whose "Function" custom host vital is set to "Point of sale"
    label_membership_type: host_vitals
    criteria:
      vital: custom_host_vital
      custom_host_vital_id: 2
      value: Point of sale
```

See [GitOps labels](https://fleetdm.com/docs/configuration/yaml-files#labels) for the full label schema.

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="nulmete">
<meta name="authorFullName" value="Nicolás Ulmete">
<meta name="publishedOn" value="2026-07-15">
<meta name="articleTitle" value="Custom host vitals">
<meta name="description" value="Define custom host fields, set a value per host, and use them as variables across your hosts.">
