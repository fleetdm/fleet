# Block pip packages on macOS and Linux

Users can install Python packages with pip, usually without admin rights. Use Fleet to block packages you don't trust, remove ones that are already installed, and keep the block in place.

## Prerequisites

- Hosts enrolled in Fleet.
- Scripts enabled. If you use Fleet's MDM features on macOS, scripts are enabled by default. On Linux, and on macOS without MDM, pass the `--enable-scripts` flag when you generate the `fleetd` package.
- Fleet Premium, to run the scripts automatically when a host fails a policy.

## How pip blocks packages

pip has no setting to block packages. Instead, a system-wide pip config file points pip to a constraints file that asks for a version of each blocked package that doesn't exist, like `cowsay<0`. pip and pipx then refuse to install the package.

| OS | pip config file |
| -- | --------------- |
| Linux | `/etc/pip.conf` |
| macOS | `/Library/Application Support/pip/pip.conf` |

> **Note:** This is a guardrail, not a hard control. It stops installs through pip and pipx. Users can still install blocked packages by telling pip to ignore config files (`PIP_CONFIG_FILE=/dev/null`), by adding their own `pip.conf` that clears the constraint, or by using a different installer, like uv. If those packages are in a location Fleet detects, the [removal policy](https://fleetdm.com/guides/block-pip-packages-on-macos-and-linux#run-automatically-with-policies) removes them the next time the policy runs.

> **Warning:** Don't block packages that other packages depend on. pip doesn't refuse the install. Instead, it may install a much older version of the package that needs it. For example, blocking `urllib3` made pip install `requests` 2.15.1, a release from 2017.

## What Fleet can detect

Fleet finds Python packages installed in these locations:

- Each user's own installs, like `~/.local/lib` on Linux and `~/Library/Python` on macOS
- Virtual environments in `~/.virtualenvs` and `~/.local/share/virtualenvs`
- Apps installed with pipx
- System-wide packages, including ones installed by the operating system

> **Note:** Fleet doesn't detect virtual environments inside a project folder, like `~/projects/app/.venv`. Packages in them aren't removed.

## Set the package list

Store the blocked packages in a [custom variable](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles), so you don't need to edit the scripts when the list changes.

1. In Fleet, go to **Controls > Variables** and select **Add variable**.
2. Add `PIP_BLOCKED_PACKAGES` with the packages to block, like `cowsay pyjokes`.

Separate names with spaces. To look up a package's exact name, search [pypi.org](https://pypi.org). To see what's already installed on your hosts, run the report in [Verify](https://fleetdm.com/guides/block-pip-packages-on-macos-and-linux#verify).

Scripts reference the variable as `$FLEET_SECRET_PIP_BLOCKED_PACKAGES`. Fleet fills in the value when it sends a script to a host.

> **Note:** Custom variables apply to all fleets, and Fleet hides their values in the UI. To block different packages on different fleets, create a variable for each list, like `PIP_BLOCKED_PACKAGES_SERVERS`, and a copy of each script that uses it.

## Block packages

1. Save the following as `pip-blocked-packages.sh`.

```bash
#!/bin/bash

read -ra PACKAGES <<< "$FLEET_SECRET_PIP_BLOCKED_PACKAGES"

mkdir -p /etc/fleet
LIST_FILE=/etc/fleet/pip-blocked-packages.txt
CONSTRAINTS_FILE=/etc/fleet/pip-constraints.txt

if [ "$(uname)" = "Darwin" ]; then
  CONF_FILE="/Library/Application Support/pip/pip.conf"
else
  CONF_FILE=/etc/pip.conf
fi
mkdir -p "$(dirname "$CONF_FILE")"

: > "$LIST_FILE"
: > "$CONSTRAINTS_FILE"
for pkg in "${PACKAGES[@]}"; do
  echo "$pkg" >> "$LIST_FILE"
  echo "$pkg<0" >> "$CONSTRAINTS_FILE"
done

printf '[install]\nconstraint = %s\n' "$CONSTRAINTS_FILE" > "$CONF_FILE"

chown root "$LIST_FILE" "$CONSTRAINTS_FILE" "$CONF_FILE"
chmod 644 "$LIST_FILE" "$CONSTRAINTS_FILE" "$CONF_FILE"
```

> **Note:** Fleet replaces `$FLEET_SECRET_PIP_BLOCKED_PACKAGES` before the script reaches the host. To test the script outside Fleet, replace the variable with package names first.

2. In Fleet, go to **Controls > Scripts** and upload the script.
3. To run the script on a host, open the host's page and select **Actions > Run script**. To run it automatically on hosts that fail a policy, see [Run automatically with policies](https://fleetdm.com/guides/block-pip-packages-on-macos-and-linux#run-automatically-with-policies).

The script writes the constraints to `/etc/fleet/pip-constraints.txt` and points the pip config file to it. It also writes the package names to `/etc/fleet/pip-blocked-packages.txt`, one per line, for the [policy](https://fleetdm.com/guides/block-pip-packages-on-macos-and-linux#run-automatically-with-policies) that checks for blocked packages. All three files are owned by root, so only users with `sudo` rights can change them.

> **Warning:** This script replaces the pip config file. If you manage other pip settings in it, add them to the script.

Blocking a package doesn't remove copies that are already installed. To remove them, see [Remove installed packages](https://fleetdm.com/guides/block-pip-packages-on-macos-and-linux#remove-installed-packages).

## Remove installed packages

pip removes a package even if other packages need it, which breaks them. To avoid this, the script checks each package first and skips any that other packages still need.

1. Save the following as `pip-package-removal.sh`. It uses the same variable as the blocking script.

```bash
#!/bin/bash

read -ra PACKAGES <<< "$FLEET_SECRET_PIP_BLOCKED_PACKAGES"

shopt -s nullglob
cd /tmp
STATUS=0

for home in /home/* /Users/*; do
  user=$(basename "$home")
  id "$user" >/dev/null 2>&1 || continue

  PYTHONS=("$home"/.virtualenvs/*/bin/python "$home"/.local/share/virtualenvs/*/bin/python "$home"/.local/share/pipx/venvs/*/bin/python)
  if [ "$(uname)" != "Darwin" ] || xcode-select -p >/dev/null 2>&1; then
    [ -x /usr/bin/python3 ] && PYTHONS+=(/usr/bin/python3)
  fi

  for py in "${PYTHONS[@]}"; do
    for pkg in "${PACKAGES[@]}"; do
      info=$(sudo -u "$user" -H "$py" -m pip show "$pkg" 2>/dev/null) || continue
      location=$(awk -F': ' '/^Location:/{print $2}' <<< "$info")
      required=$(awk -F': ' '/^Required-by:/{print $2}' <<< "$info")

      case "$location" in
        "$home"/*) ;;
        *) echo "Outside home: $pkg in $location (not removed)"; continue ;;
      esac

      if [ -n "$required" ]; then
        echo "Skipped: $pkg in $location is required by: $required"
        STATUS=1
        continue
      fi

      if [ "$py" = "$home/.local/share/pipx/venvs/$pkg/bin/python" ]; then
        pipx_bin=$(command -v pipx || echo "$home/.local/bin/pipx")
        remove_cmd=(sudo -u "$user" -H "$pipx_bin" uninstall "$pkg")
      else
        remove_cmd=(sudo -u "$user" -H env PIP_BREAK_SYSTEM_PACKAGES=1 "$py" -m pip uninstall -y "$pkg")
      fi

      if "${remove_cmd[@]}"; then
        echo "Removed: $pkg from $location"
      else
        echo "Failed: $pkg in $location"
        STATUS=1
      fi
    done
  done
done

exit $STATUS
```

2. In Fleet, go to **Controls > Scripts** and upload the script.
3. To run the script on a host, open the host's page and select **Actions > Run script**. To run it automatically on hosts that fail a policy, see [Run automatically with policies](https://fleetdm.com/guides/block-pip-packages-on-macos-and-linux#run-automatically-with-policies).

For each user, the script checks their own installs, virtual environments in `~/.virtualenvs` and `~/.local/share/virtualenvs`, and pipx apps. It removes pipx apps with `pipx uninstall`, so pipx doesn't keep a broken entry. On macOS, it skips `/usr/bin/python3` if the Command Line Tools aren't installed, so users don't get an install prompt.

The script only removes packages inside users' home folders. Packages installed by the operating system, like the ones in `/usr/lib/python3/dist-packages` on Ubuntu, are listed as `Outside home` and left in place. To block those, use your OS's package manager. For example, see [Block apt packages on Ubuntu](https://fleetdm.com/guides/block-apt-packages-on-ubuntu).

If other packages need a blocked package, the script skips it and lists them, like `Skipped: urllib3 in /home/alice/.virtualenvs/demo/lib/python3.14/site-packages is required by: requests`. The script run then shows as failed in Fleet.

> **Note:** When the script skips a package, it exits with an error, and the policy automation retries it, up to 3 attempts in total. After that, the host keeps failing the policy and Fleet doesn't run the script again, so blocked packages installed in the meantime aren't removed. Remove or block the packages that depend on the skipped package, or remove it from your blocked list. To run the automation again right away, open the policy and select **Reset policy** under **Automation runs**. After the host passes the policy, the automation runs the next time the host fails it.

## Run automatically with policies

Add two policies that run the scripts when a host fails them. The first puts the blocking files back if either is missing. The second removes blocked packages from users' home folders, including ones installed before you added the block. It reads the names from `/etc/fleet/pip-blocked-packages.txt`, so you don't need to edit it when the list changes.

1. In Fleet, go to **Policies**, select your fleet, and select **Add policy**.
2. Enter the following query:

```sql
SELECT 1 WHERE (
  SELECT COUNT(*) FROM file
  WHERE path IN ('/etc/fleet/pip-blocked-packages.txt', '/etc/fleet/pip-constraints.txt')
) = 2;
```

3. Name the policy `pip blocklist is present` and set the platforms to macOS and Linux.
4. Set the automation to run `pip-blocked-packages.sh`, then save the policy.
5. Repeat steps 1-4 for the second policy. Name it `Blocked pip packages are not installed`, set its automation to run `pip-package-removal.sh`, and use this query:

```sql
SELECT 1 WHERE NOT EXISTS (
  SELECT 1 FROM users u CROSS JOIN python_packages p USING (uid)
  WHERE p.path LIKE u.directory || '/%'
    AND LOWER(p.name) IN (SELECT LOWER(line) FROM file_lines WHERE path = '/etc/fleet/pip-blocked-packages.txt')
);
```

The query only counts packages inside users' home folders, the same ones the script removes. It also ignores uppercase and lowercase differences, because package names don't always match the case you type, like `PyYAML`.

> **Note:** The first policy only checks that the files exist. After you change the variable, run `pip-blocked-packages.sh` again. To run it on many hosts at once, see [Batch execute scripts](https://fleetdm.com/guides/scripts#batch-execute-scripts).

To learn more, see [Automatically run scripts](https://fleetdm.com/guides/policy-automation-run-script).

## Manage with GitOps

To manage these settings with [GitOps](https://fleetdm.com/docs/configuration/yaml-files):

1. Add the package list to your repository's secrets as `FLEET_SECRET_PIP_BLOCKED_PACKAGES`.
2. Pass the secret to your GitOps workflow:

```yaml
env:
  FLEET_SECRET_PIP_BLOCKED_PACKAGES: ${{ secrets.FLEET_SECRET_PIP_BLOCKED_PACKAGES }}
```

> **Note:** If you run `fleetctl gitops` from your own computer, like for a local test, skip steps 1 and 2. Instead, set the variable in the same terminal window before you run `fleetctl gitops`:
>
> ```bash
> export FLEET_SECRET_PIP_BLOCKED_PACKAGES="cowsay pyjokes"
> ```

3. Save the scripts in your GitOps repository and reference them in your fleet's YAML file:

```yaml
controls:
  scripts:
    - path: ../lib/scripts/pip-blocked-packages.sh
    - path: ../lib/scripts/pip-package-removal.sh

policies:
  - name: pip blocklist is present
    query: |
      SELECT 1 WHERE (
        SELECT COUNT(*) FROM file
        WHERE path IN ('/etc/fleet/pip-blocked-packages.txt', '/etc/fleet/pip-constraints.txt')
      ) = 2;
    platform: darwin,linux
    run_script:
      path: ../lib/scripts/pip-blocked-packages.sh
  - name: Blocked pip packages are not installed
    query: |
      SELECT 1 WHERE NOT EXISTS (
        SELECT 1 FROM users u CROSS JOIN python_packages p USING (uid)
        WHERE p.path LIKE u.directory || '/%'
          AND LOWER(p.name) IN (SELECT LOWER(line) FROM file_lines WHERE path = '/etc/fleet/pip-blocked-packages.txt')
      );
    platform: darwin,linux
    run_script:
      path: ../lib/scripts/pip-package-removal.sh
```

> **Note:** Each `path` is relative to the YAML file it's in. Change the paths to match where the scripts are saved in your repository, like `../lib/workstations/scripts/`.

To learn more, see [Custom variables](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles#gitops).

## What users see

| Situation | What happens |
| --------- | ------------ |
| Blocked package | pip stops the install: `ERROR: Cannot install cowsay because these package versions have conflicting dependencies.`, followed by `The user requested (constraint) cowsay<0`. |
| pipx | pipx stops the install with `Error installing cowsay.` and the same pip error. |
| Removed package | The package is removed without a prompt. If users try to install it again, pip blocks it. |

## Verify

1. On a host, run `cat /etc/fleet/pip-blocked-packages.txt /etc/fleet/pip-constraints.txt` and confirm both files list the packages you blocked.
2. Run `pip install <blocked package>` in a virtual environment and confirm pip refuses.

To check across all your hosts, run this report to list Python packages in users' home folders:

```sql
SELECT u.username, p.name, p.version, p.path
FROM users u CROSS JOIN python_packages p USING (uid)
WHERE p.path LIKE u.directory || '/%';
```

To check for one package, add `AND LOWER(p.name) = '<name>'`. If it was removed, the report returns no results.

> **Note:** To see Python packages on a host's **Software** tab, select **Package (Python)** in the **Types** filter. On Ubuntu, Debian, and RHEL-based hosts, Fleet lists them as `python3-<name>`, like `python3-pyyaml`.

## Troubleshoot

**A blocked package is still installed in a project**

Fleet doesn't detect virtual environments inside project folders, like `~/projects/app/.venv`. Packages in them aren't removed.

**The removal script skips a package**

Other installed packages need it. Fleet retries the script up to 3 times, and the host keeps failing the policy until the dependent packages are gone. Remove the dependent packages first, or remove the package from your blocked list.

**The script output shows `Outside home`**

The package was installed by the operating system or system-wide. The script and the policy leave these copies alone. Use your OS's package manager to remove or block them.

**Users can still install blocked packages**

Check whether the user is skipping the system pip config, like with `PIP_CONFIG_FILE=/dev/null` or their own `pip.conf`, or using another installer, like uv. These get around the block. If the package is in a location Fleet detects, the removal policy removes it the next time the policy runs.

**A host doesn't block a package you added**

Changing the variable doesn't update hosts that already have the blocking files. Run `pip-blocked-packages.sh` again on those hosts. To run it on many hosts at once, see [Batch execute scripts](https://fleetdm.com/guides/scripts#batch-execute-scripts).

**`fleetctl gitops` fails with `script file does not exist`**

A script `path` in your YAML file doesn't match where the script is saved. Paths are relative to the YAML file, so check the folder names and the file name, then run `fleetctl gitops` again.

## Further reading

- [pip constraints files](https://pip.pypa.io/en/stable/user_guide/#constraints-files)
- [Automatically run scripts](https://fleetdm.com/guides/policy-automation-run-script)
- [Detect and remove npm packages on macOS and Linux](https://fleetdm.com/guides/detect-and-remove-npm-packages-on-macos-and-linux)
- [Block apt packages on Ubuntu](https://fleetdm.com/guides/block-apt-packages-on-ubuntu)

<meta name="articleTitle" value="Block pip packages on macOS and Linux">
<meta name="authorFullName" value="Matthew Thomas">
<meta name="authorGitHubUsername" value="adriant172">
<meta name="publishedOn" value="2026-12-01">
<meta name="category" value="guides">
<meta name="description" value="Block, remove, and keep pip packages off macOS and Linux hosts with Fleet using scripts and policies.">
