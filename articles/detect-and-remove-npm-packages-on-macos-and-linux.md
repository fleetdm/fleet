# Detect and remove npm packages on macOS and Linux

Users can install Node.js packages globally with npm, often without admin rights. Use Fleet to find npm packages you don't trust and remove them automatically.

## Prerequisites

- Hosts enrolled in Fleet.
- Scripts enabled. If you use Fleet's MDM features on macOS, scripts are enabled by default. On Linux, and on macOS without MDM, pass the `--enable-scripts` flag when you generate the `fleetd` package.
- Fleet Premium, to run the scripts automatically when a host fails a policy.

## What Fleet can detect

npm has no setting to block packages, so this guide finds packages on your list and removes them each time they're installed.

Fleet finds packages installed globally with `npm install -g`, in these locations:

- System Node.js, like `/usr/local/lib/node_modules` on Ubuntu
- Homebrew Node.js, in `/opt/homebrew/lib/node_modules`
- Each user's `~/.npm-global` folder, and Node.js versions installed with version managers like nvm

> **Note:** Fleet doesn't detect packages installed inside a project with `npm install`, which go in that project's `node_modules` folder. These aren't removed.

Packages that come with another package, like `is-number` inside `is-odd`, are nested in that package's folder. The policy ignores nested packages, and the script doesn't remove them, because removing one would break the package that includes it.

## Set the package list

Store the packages to remove in a [custom variable](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles), so you don't need to edit the scripts when the list changes.

1. In Fleet, go to **Controls > Variables** and select **Add variable**.
2. Add `NPM_BLOCKED_PACKAGES` with the packages to remove, like `cowsay is-number`.

Separate names with spaces. To look up a package's exact name, search [npmjs.com](https://www.npmjs.com) or run `npm search <keyword>`. To see what's already installed on your hosts, run the report in [Verify](https://fleetdm.com/guides/detect-and-remove-npm-packages-on-macos-and-linux#verify).

Scripts reference the variable as `$FLEET_SECRET_NPM_BLOCKED_PACKAGES`. Fleet fills in the value when it sends a script to a host.

> **Note:** Custom variables apply to all fleets, and Fleet hides their values in the UI. To remove different packages on different fleets, create a variable for each list, like `NPM_BLOCKED_PACKAGES_SERVERS`, and a copy of each script that uses it.

## Write the package list to hosts

The [policy](https://fleetdm.com/guides/detect-and-remove-npm-packages-on-macos-and-linux#run-automatically-with-policies) that checks for listed packages reads the list from each host.

1. Save the following as `npm-blocked-packages.sh`.

```bash
#!/bin/bash

read -ra PACKAGES <<< "$FLEET_SECRET_NPM_BLOCKED_PACKAGES"

mkdir -p /etc/fleet
LIST_FILE=/etc/fleet/npm-blocked-packages.txt

printf '%s\n' "${PACKAGES[@]}" > "$LIST_FILE"
chown root "$LIST_FILE"
chmod 644 "$LIST_FILE"
```

> **Note:** Fleet replaces `$FLEET_SECRET_NPM_BLOCKED_PACKAGES` before the script reaches the host. To test the script outside Fleet, replace the variable with package names first.

2. In Fleet, go to **Controls > Scripts** and upload the script.
3. To run the script on a host, open the host's page and select **Actions > Run script**. To run it automatically on hosts that fail a policy, see [Run automatically with policies](https://fleetdm.com/guides/detect-and-remove-npm-packages-on-macos-and-linux#run-automatically-with-policies).

The script writes the package names to `/etc/fleet/npm-blocked-packages.txt`, one per line. The file is owned by root, so only users with `sudo` rights can change it.

## Remove installed packages

1. Save the following as `npm-package-removal.sh`. It uses the same variable as the list script.

```bash
#!/bin/bash

read -ra PACKAGES <<< "$FLEET_SECRET_NPM_BLOCKED_PACKAGES"

shopt -s nullglob
PREFIXES=(/usr /usr/local /opt/homebrew)
for home in /home/* /Users/*; do
  PREFIXES+=("$home/.npm-global" "$home"/.nvm/versions/node/*)
done

cd /tmp
STATUS=0

for prefix in "${PREFIXES[@]}"; do
  for pkg in "${PACKAGES[@]}"; do
    dir="$prefix/lib/node_modules/$pkg"
    [ -d "$dir" ] || continue

    owner=$(stat -c %U "$dir" 2>/dev/null || stat -f %Su "$dir")
    npm_bin="$prefix/bin/npm"
    [ -x "$npm_bin" ] || npm_bin=$(command -v npm)

    if sudo -u "$owner" -H env PATH="$prefix/bin:/usr/local/bin:/usr/bin:/bin" "$npm_bin" uninstall -g --prefix "$prefix" "$pkg"; then
      echo "Removed: $pkg from $prefix"
    else
      echo "Failed: $pkg in $prefix"
      STATUS=1
    fi
  done
done

exit $STATUS
```

2. In Fleet, go to **Controls > Scripts** and upload the script.
3. To run the script on a host, open the host's page and select **Actions > Run script**. To run it automatically on hosts that fail a policy, see [Run automatically with policies](https://fleetdm.com/guides/detect-and-remove-npm-packages-on-macos-and-linux#run-automatically-with-policies).

The script removes each listed package with `npm uninstall -g`, running as the user who owns the install folder. It covers system Node.js, Homebrew Node.js, `~/.npm-global`, and nvm. To cover another install folder, add it to the script's `PREFIXES` list.

> **Note:** If the script fails, it exits with an error, so the policy automation retries it, up to 3 attempts in total. While a host keeps failing the policy, Fleet doesn't run the script again, so packages on your list installed in the meantime aren't removed automatically. To run the automation again right away, open the policy and select **Reset policy** under **Automation runs**. After the host passes the policy, the automation runs the next time the host fails it.

## Run automatically with policies

Add two policies that run the scripts when a host fails them. The first puts the package list back if it's missing. The second removes listed packages each time they're installed. It reads the names from `/etc/fleet/npm-blocked-packages.txt`, so you don't need to edit it when the list changes.

1. In Fleet, go to **Policies**, select your fleet, and select **Add policy**.
2. Enter the following query:

```sql
SELECT 1 FROM file WHERE path = '/etc/fleet/npm-blocked-packages.txt';
```

3. Name the policy `npm blocklist is present` and set the platforms to macOS and Linux.
4. Set the automation to run `npm-blocked-packages.sh`, then save the policy.
5. Repeat steps 1-4 for the second policy. Name it `Blocked npm packages are not installed`, set its automation to run `npm-package-removal.sh`, and use this query:

```sql
SELECT 1 WHERE NOT EXISTS (
  SELECT 1 FROM npm_packages
  WHERE depth = 0
    AND name IN (SELECT line FROM file_lines WHERE path = '/etc/fleet/npm-blocked-packages.txt')
);
```

`depth = 0` limits the policy to top-level packages, so nested packages don't make it fail.

> **Note:** The first policy only checks that the file exists. After you change the variable, run `npm-blocked-packages.sh` again. To run it on many hosts at once, see [Batch execute scripts](https://fleetdm.com/guides/scripts#batch-execute-scripts).

To learn more, see [Automatically run scripts](https://fleetdm.com/guides/policy-automation-run-script).

## Manage with GitOps

To manage these settings with [GitOps](https://fleetdm.com/docs/configuration/yaml-files):

1. Add the package list to your repository's secrets as `FLEET_SECRET_NPM_BLOCKED_PACKAGES`.
2. Pass the secret to your GitOps workflow:

```yaml
env:
  FLEET_SECRET_NPM_BLOCKED_PACKAGES: ${{ secrets.FLEET_SECRET_NPM_BLOCKED_PACKAGES }}
```

> **Note:** If you run `fleetctl gitops` from your own computer, like for a local test, skip steps 1 and 2. Instead, set the variable in the same terminal window before you run `fleetctl gitops`:
>
> ```bash
> export FLEET_SECRET_NPM_BLOCKED_PACKAGES="cowsay is-number"
> ```

3. Save the scripts in your GitOps repository and reference them in your fleet's YAML file:

```yaml
controls:
  scripts:
    - path: ../lib/scripts/npm-blocked-packages.sh
    - path: ../lib/scripts/npm-package-removal.sh

policies:
  - name: npm blocklist is present
    query: SELECT 1 FROM file WHERE path = '/etc/fleet/npm-blocked-packages.txt';
    platform: darwin,linux
    run_script:
      path: ../lib/scripts/npm-blocked-packages.sh
  - name: Blocked npm packages are not installed
    query: |
      SELECT 1 WHERE NOT EXISTS (
        SELECT 1 FROM npm_packages
        WHERE depth = 0
          AND name IN (SELECT line FROM file_lines WHERE path = '/etc/fleet/npm-blocked-packages.txt')
      );
    platform: darwin,linux
    run_script:
      path: ../lib/scripts/npm-package-removal.sh
```

> **Note:** Each `path` is relative to the YAML file it's in. Change the paths to match where the scripts are saved in your repository, like `../lib/workstations/scripts/`.

To learn more, see [Custom variables](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles#gitops).

## What users see

npm doesn't stop users from installing a package on your list. The next time the policy runs and the host fails it, Fleet removes the package without a prompt. Packages installed inside a project aren't affected.

## Verify

1. On a host, run `cat /etc/fleet/npm-blocked-packages.txt` and confirm it lists the packages you want removed.
2. Install a listed package with `npm install -g <name>`. On the host's page in Fleet, select **Refetch**, then confirm the package is removed.

To check across all your hosts, run this report to list globally installed npm packages:

```sql
SELECT name, version, path FROM npm_packages WHERE depth = 0;
```

To check for one package, add `AND name = '<name>'`. If it was removed, the report returns no results.

> **Note:** To see npm packages on a host's **Software** tab, select **Package (npm)** in the **Types** filter. Packages installed inside a project don't appear.

## Troubleshoot

**A listed package is still installed in a project**

Fleet only detects global installs. Packages installed with `npm install` inside a project folder aren't detected or removed.

**The policy keeps failing after the script runs**

Check the package's path with the report in [Verify](https://fleetdm.com/guides/detect-and-remove-npm-packages-on-macos-and-linux#verify). The script only removes packages from system Node.js, Homebrew Node.js, `~/.npm-global`, and nvm. Remove packages from other folders manually, or add the folder to the script's `PREFIXES` list.

**A host doesn't remove a package you added**

Changing the variable doesn't update hosts that already have the list file. Run `npm-blocked-packages.sh` again on those hosts. To run it on many hosts at once, see [Batch execute scripts](https://fleetdm.com/guides/scripts#batch-execute-scripts).

**`fleetctl gitops` fails with `script file does not exist`**

A script `path` in your YAML file doesn't match where the script is saved. Paths are relative to the YAML file, so check the folder names and the file name, then run `fleetctl gitops` again.

## Further reading

- [Automatically run scripts](https://fleetdm.com/guides/policy-automation-run-script)
- [Block pip packages on macOS and Linux](https://fleetdm.com/guides/block-pip-packages-on-macos-and-linux)
- [Block Homebrew packages on macOS](https://fleetdm.com/guides/block-homebrew-packages-on-macos)

<meta name="articleTitle" value="Detect and remove npm packages on macOS and Linux">
<meta name="authorFullName" value="Matthew Thomas">
<meta name="authorGitHubUsername" value="adriant172">
<meta name="publishedOn" value="2026-12-01">
<meta name="category" value="guides">
<meta name="description" value="Find npm packages you don't trust on macOS and Linux hosts and remove them automatically with Fleet scripts and policies.">
