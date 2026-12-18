# Update outdated Homebrew packages on macOS

Use Fleet to find Homebrew formulae and casks that have a newer version, and update them automatically when a host fails a policy.

## Prerequisites

- macOS hosts with Homebrew and fleetd 1.63.0 or later.
- Scripts enabled. If you deploy `fleetd` without MDM, pass the `--enable-scripts` flag during installation.
- Fleet Premium, to run the script automatically when a host fails a policy.

## Find outdated packages

Run this report to list outdated packages on your hosts:

```sql
SELECT name, type, installed_version, current_version FROM homebrew_outdated;
```

> **Note:** The `homebrew_outdated` table runs as the logged-in user. Hosts with no one logged in return no rows.

## Update a package

1. Save the following as `homebrew-upgrade.sh`. Replace `ffmpeg` with the package you want to keep up to date.

```bash
#!/bin/bash

PACKAGE="ffmpeg"

if [ -x /opt/homebrew/bin/brew ]; then
  BREW=/opt/homebrew/bin/brew
elif [ -x /usr/local/bin/brew ]; then
  BREW=/usr/local/bin/brew
else
  echo "Homebrew not found"
  exit 0
fi

BREW_USER=$(stat -f%Su "$BREW")
cd /tmp
sudo -u "$BREW_USER" -H "$BREW" upgrade "$PACKAGE"
```

Homebrew doesn't run as root, so the script runs `brew` as the user who owns the Homebrew installation.

2. In Fleet, go to **Controls > Scripts** and upload the script.
3. Go to **Policies**, select your fleet, and select **Add policy**. Enter this query, with the same package name:

```sql
SELECT 1 WHERE NOT EXISTS (
  SELECT 1 FROM homebrew_outdated WHERE name = 'ffmpeg'
);
```

4. Name the policy `macOS - ffmpeg is up to date`, set the platform to macOS, set the automation to run `homebrew-upgrade.sh`, and save the policy.

When a host fails the policy, Fleet runs the script. To learn more, see [Automatically run scripts](https://fleetdm.com/guides/policy-automation-run-script).

## Further reading

- [`homebrew_outdated` table](https://fleetdm.com/tables/homebrew_outdated)
- [Block Homebrew packages on macOS](https://fleetdm.com/guides/block-homebrew-packages-on-macos)

<meta name="articleTitle" value="Update outdated Homebrew packages on macOS">
<meta name="authorFullName" value="Noah Talerman">
<meta name="authorGitHubUsername" value="noahtalerman">
<meta name="publishedOn" value="2026-12-17">
<meta name="category" value="guides">
<meta name="description" value="Find outdated Homebrew packages on macOS hosts and update them automatically with Fleet policies and scripts.">
