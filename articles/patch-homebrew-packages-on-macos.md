# Patch Homebrew packages on macOS

Fleet detects vulnerable Homebrew packages, but it doesn't update them. Use a policy and a script to patch a package automatically when it's out of date.

## Prerequisites

- macOS hosts with Homebrew and fleetd 1.63.0 or later.
- Scripts enabled. If you deploy fleetd without MDM, pass the `--enable-scripts` flag during installation.
- Fleet Premium, to run a script when a host fails a policy.

## Find outdated packages

In Fleet, go to **Reports** and run this report:

```sql
SELECT name, type, installed_version, current_version FROM homebrew_outdated;
```

> **Note:** The `homebrew_outdated` table runs as the logged-in user. Hosts with no one logged in return no rows.

## Patch a package

1. Save this script as `patch-homebrew-package.sh`. Replace `ffmpeg` with the package to patch.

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

# Homebrew doesn't run as root, so run brew as the user who owns it.
BREW_USER=$(stat -f%Su "$BREW")
cd /tmp
sudo -u "$BREW_USER" -H "$BREW" upgrade "$PACKAGE"
```

2. Go to **Controls > Scripts** and upload the script.
3. Go to **Policies**, select your fleet, and select **Add policy**. Use this query, with the same package name:

```sql
SELECT 1 WHERE NOT EXISTS (
  SELECT 1 FROM homebrew_outdated o
  WHERE o.name = 'ffmpeg'
    AND NOT EXISTS (
      SELECT 1 FROM homebrew_packages p
      WHERE p.name = o.name AND p.version = o.current_version
    )
);
```

The `homebrew_outdated` table caches its results for up to 5 minutes. The query also checks `homebrew_packages`, so the host passes as soon as the latest version is installed.

4. Name the policy `macOS - ffmpeg is up to date` and set the platform to macOS.
5. Set the automation to run `patch-homebrew-package.sh`, then save the policy.

When a host fails the policy, Fleet runs the script. Repeat these steps for each package you want to patch.


## Troubleshoot

**The script fails**

Open the script run in the host's **Activity** to see Homebrew's error, then find the error below.

**`Your Command Line Tools (CLT) does not support macOS`**

The host's Command Line Tools are out of date. This is common right after a macOS upgrade. Run this script on the host to install the latest version from Software Update, then run `patch-homebrew-package.sh` again.

```bash
#!/bin/bash

# Makes Software Update list the Command Line Tools.
touch /tmp/.com.apple.dt.CommandLineTools.installondemand.in-progress
LABEL=$(softwareupdate --list 2>/dev/null | grep -E '\* Label: Command Line Tools' | tail -1 | sed 's/^.*Label: //')
if [ -n "$LABEL" ]; then
  softwareupdate --install "$LABEL" --verbose
fi
rm -f /tmp/.com.apple.dt.CommandLineTools.installondemand.in-progress
```

If the script times out, the download took longer than Fleet's default 5-minute script timeout. Set [`script_execution_timeout`](https://fleetdm.com/docs/configuration/agent-configuration#script-execution-timeout) in your fleet's agent options and run it again:

```yaml
agent_options:
  script_execution_timeout: 1800
```

**`Your Xcode (<version>) at /Applications/Xcode.app is too outdated`**

Homebrew doesn't need Xcode, but if Xcode is installed and out of date, Homebrew won't update packages. Update or remove Xcode, then run `patch-homebrew-package.sh` again.

- If the host needs Xcode, add Xcode as an [App Store app](https://fleetdm.com/guides/install-app-store-apps) in Fleet and install it on the host.
- If the host doesn't need Xcode, run this script to remove it:

```bash
#!/bin/bash

rm -rf /Applications/Xcode.app
```

**`Warning: You are using macOS on Intel x86_64`** on an Apple silicon Mac

Homebrew is installed in `/usr/local` and runs under Rosetta, which Homebrew doesn't support. Packages build from source instead of downloading, and builds can fail.

1. Download `Homebrew.pkg` from [Homebrew's latest release](https://github.com/Homebrew/brew/releases/latest), [add it as a custom package](https://fleetdm.com/guides/deploy-software-packages) in Fleet, and install it on the host. It installs Homebrew in `/opt/homebrew` for the logged-in user.
2. Ask the end user to reinstall the packages they need with `/opt/homebrew/bin/brew install`, then run `patch-homebrew-package.sh` again.

## Further reading

- [`homebrew_outdated` table](https://fleetdm.com/tables/homebrew_outdated)
- [Automatically run scripts](https://fleetdm.com/guides/policy-automation-run-script)
- [Block Homebrew packages on macOS](https://fleetdm.com/guides/block-homebrew-packages-on-macos)

<meta name="articleTitle" value="Patch Homebrew packages on macOS">
<meta name="authorFullName" value="Noah Talerman">
<meta name="authorGitHubUsername" value="noahtalerman">
<meta name="publishedOn" value="2026-12-17">
<meta name="category" value="guides">
<meta name="description" value="Patch outdated Homebrew packages on macOS hosts automatically with Fleet policies and scripts.">
