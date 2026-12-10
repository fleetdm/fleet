# Detect and remove JetBrains plugins on macOS and Linux

Users can install plugins in JetBrains IDEs, like PyCharm and IntelliJ IDEA, without admin rights. Use Fleet to find plugins you don't trust and remove them automatically.

## Prerequisites

- Hosts enrolled in Fleet.
- Scripts enabled. If you use Fleet's MDM features on macOS, scripts are enabled by default. On Linux, and on macOS without MDM, pass the `--enable-scripts` flag when you generate the `fleetd` package.
- Fleet Premium, to run the scripts automatically when a host fails a policy.

## What Fleet can detect

JetBrains IDEs don't have a setting Fleet can use to block plugins, so this guide finds plugins on your list and removes them each time they're installed. To block plugins before they're installed, JetBrains offers [plugin controls in JetBrains IDE Services](https://www.jetbrains.com/help/ide-services/manage-available-plugins.html), a separate JetBrains product.

Fleet finds plugins that users install, from the JetBrains Marketplace or from disk. Plugins bundled with the IDE aren't listed. Disabled plugins are still listed, because they're still installed.

Each user's plugins are in a folder for each IDE and version:

| OS | Plugin folder |
| -- | ------------- |
| Linux | `~/.local/share/JetBrains/<IDE and version>/`, like `~/.local/share/JetBrains/PyCharm2026.3/` |
| macOS | `~/Library/Application Support/JetBrains/<IDE and version>/plugins/` |

> **Note:** Disabling plugins with the IDE's `disabled_plugins.txt` file doesn't keep them off. Users can turn them back on in the IDE, and a plugin listed in the file installs as enabled.

## Set the plugin list

Store the plugins to remove in a [custom variable](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles), so you don't need to edit the scripts when the list changes.

1. In Fleet, go to **Controls > Variables** and select **Add variable**.
2. Add `JETBRAINS_PLUGINS_TO_REMOVE` with the plugins to remove, like `intellij-rainbow-brackets,NyanProgressBar.jar`.

Separate plugins with commas. For each plugin, use the last part of its path, not its display name, because they often differ. For example, Rainbow Brackets is installed as `intellij-rainbow-brackets`. Plugins installed as a single file end in `.jar`, so include `.jar`. To see the paths of plugins installed on your hosts, run the report in [Verify](https://fleetdm.com/guides/detect-and-remove-jetbrains-plugins-on-macos-and-linux#verify).

Scripts reference the variable as `$FLEET_SECRET_JETBRAINS_PLUGINS_TO_REMOVE`. Fleet fills in the value when it sends a script to a host.

> **Note:** Custom variables apply to all fleets, and Fleet hides their values in the UI. To remove different plugins on different fleets, create a variable for each list, like `JETBRAINS_PLUGINS_TO_REMOVE_SERVERS`, and a copy of each script that uses it.

## Write the plugin list to hosts

The [policy](https://fleetdm.com/guides/detect-and-remove-jetbrains-plugins-on-macos-and-linux#run-automatically-with-policies) that checks for listed plugins reads the list from each host.

1. Save the following as `jetbrains-plugins-to-remove.sh`.

```bash
#!/bin/bash

IFS=',' read -ra PLUGINS <<< "$FLEET_SECRET_JETBRAINS_PLUGINS_TO_REMOVE"

mkdir -p /etc/fleet
LIST_FILE=/etc/fleet/jetbrains-plugins-to-remove.txt

: > "$LIST_FILE"
for plugin in "${PLUGINS[@]}"; do
  plugin="${plugin#"${plugin%%[![:space:]]*}"}"
  plugin="${plugin%"${plugin##*[![:space:]]}"}"
  case "$plugin" in
    ""|.|..|*/*) continue ;;
  esac
  echo "$plugin" >> "$LIST_FILE"
done

chown root "$LIST_FILE"
chmod 644 "$LIST_FILE"
```

> **Note:** Fleet replaces `$FLEET_SECRET_JETBRAINS_PLUGINS_TO_REMOVE` before the script reaches the host. To test the script outside Fleet, replace the variable with plugin names first.

2. In Fleet, go to **Controls > Scripts** and upload the script.
3. To run the script on a host, open the host's page and select **Actions > Run script**. To run it automatically on hosts that fail a policy, see [Run automatically with policies](https://fleetdm.com/guides/detect-and-remove-jetbrains-plugins-on-macos-and-linux#run-automatically-with-policies).

The script writes the plugin names to `/etc/fleet/jetbrains-plugins-to-remove.txt`, one per line. It trims spaces around each name and skips names that contain `/`. The file is owned by root, so only users with `sudo` rights can change it.

## Remove installed plugins

1. Save the following as `jetbrains-plugin-removal.sh`. It uses the same variable as the list script.

```bash
#!/bin/bash

IFS=',' read -ra PLUGINS <<< "$FLEET_SECRET_JETBRAINS_PLUGINS_TO_REMOVE"

shopt -s nullglob
STATUS=0

for plugin in "${PLUGINS[@]}"; do
  plugin="${plugin#"${plugin%%[![:space:]]*}"}"
  plugin="${plugin%"${plugin##*[![:space:]]}"}"

  case "$plugin" in
    ""|.|..|*/*) [ -n "$plugin" ] && echo "Skipped: invalid name: $plugin"; continue ;;
  esac

  found=0
  for plugins_dir in /home/*/.local/share/JetBrains/*/ /root/.local/share/JetBrains/*/ "/Users/"*"/Library/Application Support/JetBrains/"*/plugins/; do
    target="${plugins_dir}${plugin}"
    [ -e "$target" ] || continue
    found=1

    if rm -rf "$target"; then
      echo "Removed: $plugin from $plugins_dir"
    else
      echo "Failed: $plugin in $plugins_dir"
      STATUS=1
    fi
  done

  [ "$found" -eq 0 ] && echo "Not installed: $plugin"
done

exit $STATUS
```

2. In Fleet, go to **Controls > Scripts** and upload the script.
3. To run the script on a host, open the host's page and select **Actions > Run script**. To run it automatically on hosts that fail a policy, see [Run automatically with policies](https://fleetdm.com/guides/detect-and-remove-jetbrains-plugins-on-macos-and-linux#run-automatically-with-policies).

For every user, the script deletes each listed plugin's folder or `.jar` file from each JetBrains IDE's plugin folder. If the IDE is open, it still shows the plugin as installed until the user restarts the IDE.

> **Note:** If the script fails, it exits with an error, so the policy automation retries it, up to 3 attempts in total. While a host keeps failing the policy, Fleet doesn't run the script again, so plugins on your list installed in the meantime aren't removed automatically. To run the automation again right away, open the policy and select **Reset policy** under **Automation runs**. After the host passes the policy, the automation runs the next time the host fails it.

## Run automatically with policies

Add two policies that run the scripts when a host fails them. The first puts the plugin list back if it's missing. The second removes listed plugins each time they're installed. It reads the names from `/etc/fleet/jetbrains-plugins-to-remove.txt`, so you don't need to edit it when the list changes.

1. In Fleet, go to **Policies**, select your fleet, and select **Add policy**.
2. Enter the following query:

```sql
SELECT 1 FROM file WHERE path = '/etc/fleet/jetbrains-plugins-to-remove.txt';
```

3. Name the policy `JetBrains plugin list is present` and set the platforms to macOS and Linux.
4. Set the automation to run `jetbrains-plugins-to-remove.sh`, then save the policy.
5. Repeat steps 1-4 for the second policy. Name it `Listed JetBrains plugins are not installed`, set its automation to run `jetbrains-plugin-removal.sh`, and use this query:

```sql
SELECT 1 WHERE NOT EXISTS (
  SELECT 1 FROM users u CROSS JOIN jetbrains_plugins j USING (uid)
  CROSS JOIN file_lines f
  WHERE f.path = '/etc/fleet/jetbrains-plugins-to-remove.txt'
    AND substr(j.path, -length(f.line) - 1) = '/' || f.line
);
```

> **Note:** The first policy only checks that the file exists. After you change the variable, run `jetbrains-plugins-to-remove.sh` again. To run it on many hosts at once, see [Batch execute scripts](https://fleetdm.com/guides/scripts#batch-execute-scripts).

To learn more, see [Automatically run scripts](https://fleetdm.com/guides/policy-automation-run-script).

## Manage with GitOps

To manage these settings with [GitOps](https://fleetdm.com/docs/configuration/yaml-files):

1. Add the plugin list to your repository's secrets as `FLEET_SECRET_JETBRAINS_PLUGINS_TO_REMOVE`.
2. Pass the secret to your GitOps workflow:

```yaml
env:
  FLEET_SECRET_JETBRAINS_PLUGINS_TO_REMOVE: ${{ secrets.FLEET_SECRET_JETBRAINS_PLUGINS_TO_REMOVE }}
```

> **Note:** If you run `fleetctl gitops` from your own computer, like for a local test, skip steps 1 and 2. Instead, set the variable in the same terminal window before you run `fleetctl gitops`:
>
> ```bash
> export FLEET_SECRET_JETBRAINS_PLUGINS_TO_REMOVE="intellij-rainbow-brackets,NyanProgressBar.jar"
> ```

3. Save the scripts in your GitOps repository and reference them in your fleet's YAML file:

```yaml
controls:
  scripts:
    - path: ../lib/scripts/jetbrains-plugins-to-remove.sh
    - path: ../lib/scripts/jetbrains-plugin-removal.sh

policies:
  - name: JetBrains plugin list is present
    query: SELECT 1 FROM file WHERE path = '/etc/fleet/jetbrains-plugins-to-remove.txt';
    platform: darwin,linux
    run_script:
      path: ../lib/scripts/jetbrains-plugins-to-remove.sh
  - name: Listed JetBrains plugins are not installed
    query: |
      SELECT 1 WHERE NOT EXISTS (
        SELECT 1 FROM users u CROSS JOIN jetbrains_plugins j USING (uid)
        CROSS JOIN file_lines f
        WHERE f.path = '/etc/fleet/jetbrains-plugins-to-remove.txt'
          AND substr(j.path, -length(f.line) - 1) = '/' || f.line
      );
    platform: darwin,linux
    run_script:
      path: ../lib/scripts/jetbrains-plugin-removal.sh
```

> **Note:** Each `path` is relative to the YAML file it's in. Change the paths to match where the scripts are saved in your repository, like `../lib/workstations/scripts/`.

To learn more, see [Custom variables](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles#gitops).

## What users see

The IDE doesn't stop users from installing a plugin on your list. The next time the policy runs and the host fails it, Fleet removes the plugin without a prompt. If the IDE is open, the plugin still shows as installed until the user restarts the IDE.

## Verify

1. On a host, run `cat /etc/fleet/jetbrains-plugins-to-remove.txt` and confirm it lists the plugins you want removed.
2. Install a listed plugin in a JetBrains IDE. On the host's page in Fleet, select **Refetch**. After the script runs, select **Refetch** again, then confirm the plugin is no longer on the host's **Software** tab. JetBrains plugins have the type **IDE extension** followed by the IDE, like **IDE extension (PyCharm)**.

To check across all your hosts, run this report to list installed JetBrains plugins:

```sql
SELECT u.username, j.product_type, j.name, j.version, j.path
FROM users u CROSS JOIN jetbrains_plugins j USING (uid);
```

To check for one plugin, add `WHERE j.path LIKE '%/<name>'`. If it was removed, the report returns no results.

## Troubleshoot

**The policy keeps failing, but the script says `Not installed`**

The name on your list doesn't match the end of the plugin's path. This happens when you use the plugin's display name, like `Rainbow Brackets`. Run the report in [Verify](https://fleetdm.com/guides/detect-and-remove-jetbrains-plugins-on-macos-and-linux#verify), copy the last part of the plugin's `path`, like `intellij-rainbow-brackets` or `NyanProgressBar.jar`, and update the variable. Then run `jetbrains-plugins-to-remove.sh` again.

**A removed plugin still shows in the IDE**

The IDE was open when the script ran. The plugin's folder is already deleted, so it's gone after the user restarts the IDE.

**A host doesn't remove a plugin you added**

Changing the variable doesn't update hosts that already have the list file. Run `jetbrains-plugins-to-remove.sh` again on those hosts. To run it on many hosts at once, see [Batch execute scripts](https://fleetdm.com/guides/scripts#batch-execute-scripts).

**`fleetctl gitops` fails with `script file does not exist`**

A script `path` in your YAML file doesn't match where the script is saved. Paths are relative to the YAML file, so check the folder names and the file name, then run `fleetctl gitops` again.

## Further reading

- [Automatically run scripts](https://fleetdm.com/guides/policy-automation-run-script)
- [Detect and remove npm packages on macOS and Linux](https://fleetdm.com/guides/detect-and-remove-npm-packages-on-macos-and-linux)
- [Manage available plugins in JetBrains IDE Services](https://www.jetbrains.com/help/ide-services/manage-available-plugins.html)

<meta name="articleTitle" value="Detect and remove JetBrains plugins on macOS and Linux">
<meta name="authorFullName" value="Matthew Thomas">
<meta name="authorGitHubUsername" value="adriant172">
<meta name="publishedOn" value="2026-12-09">
<meta name="category" value="guides">
<meta name="description" value="Find JetBrains IDE plugins you don't trust on macOS and Linux hosts and remove them automatically with Fleet scripts and policies.">
