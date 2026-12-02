# Install dependent software in order with policy automations

Some apps need another piece of software, like a runtime or framework, installed first. Fleet doesn't support install ordering or dependencies between policy-triggered installs. Each policy's `install_software` automation targets one software item, and policies run independently on each host's check-in cadence, so there's no guarantee which install runs first. On macOS, Windows, and Linux hosts, this guide covers two ways to install a prerequisite before the app that depends on it: gate the app's policy on the prerequisite, or install both from one custom install script. Each option covers the steps in the Fleet UI and in GitOps.

## Prerequisites

- Fleet Premium. Policy automations that install software are a Premium feature.
- To use GitOps, a GitOps repository for your Fleet instance. If you manage Fleet in the UI, you don't need one.
- Both the prerequisite and the dependent app added to the same fleet (or "Unassigned"). Policy automations can only install software defined in the same fleet as the policy.

> **Note:** Listing two software items under one `install_software` key isn't valid. Each policy installs exactly one software item.

## Choose an approach

| | Two gated policies | Custom install script |
|---|---|---|
| **How it works** | The app's policy only fails after the prerequisite is installed | One script installs the prerequisite, then the app |
| **Prerequisite tracked in Fleet** | Yes, it's its own software item with its own install status | No, Fleet only sees the app's install |
| **Timing** | The app installs on a later policy run, usually within minutes of the prerequisite | Both install in the same run |
| **Maintenance** | Two policies, no custom scripts | You maintain the full install script, including the app's install command |
| **Supported software** | Fleet-maintained apps, custom packages, and macOS App Store apps | Fleet-maintained apps and custom packages only |

Use two gated policies when the prerequisite is something you want Fleet to install and report on, or when the dependent app is an App Store app. Use a custom install script when the prerequisite only exists to support one app and you need both installed in a single run.

## Option 1: Gate the app's policy on the prerequisite

Create two policies:

1. The prerequisite's policy fails when the prerequisite is missing, which triggers its install.
2. The app's policy passes while the prerequisite is missing. It only fails when the prerequisite is present and the app is missing, which triggers the app's install.

This works with Fleet's default automation behavior. Fleet triggers an install when a policy starts failing on a host, either on its first result or when it changes from passing to failing. After the prerequisite installs, the app's policy flips from passing to failing on the next policy run, and Fleet installs the app. If the prerequisite install fails, the app's policy keeps passing, so Fleet never tries to install the app without its prerequisite.

> **Note:** The app installs on a later policy run, not in the same run as the prerequisite. After the prerequisite installs successfully, Fleet asks the host to refetch, which re-runs its policies, so the app typically installs within a few minutes. If the refetch doesn't happen, the app installs after the next [policy update interval](https://fleetdm.com/docs/configuration/fleet-server-configuration#osquery-policy-update-interval) (1 hour by default).

### Write the policy queries

The examples use real prerequisite and app pairs: BasicTeX before TeXShop on macOS, Git before TortoiseGit on Windows, and R before RStudio on Linux. For your own software, use the names your hosts report. Find them on the host's **Software** tab or in the [software inventory](https://fleetdm.com/guides/software-inventory-reference).

**macOS** uses the `apps` table for apps. BasicTeX is a package with no app bundle, so its check looks for a file it installs:

```sql
-- BasicTeX: passes when BasicTeX is installed
SELECT 1 FROM file WHERE path = '/Library/TeX/texbin/pdflatex';

-- TeXShop: passes when BasicTeX is missing or TeXShop is installed
SELECT 1 WHERE NOT EXISTS (
  SELECT 1 FROM file WHERE path = '/Library/TeX/texbin/pdflatex'
) OR EXISTS (
  SELECT 1 FROM apps WHERE bundle_identifier = 'TeXShop'
);
```

When the prerequisite is an app, check `apps` by `bundle_identifier`, like the TeXShop check. For a package, you can also check the `package_receipts` table by package ID (`SELECT 1 FROM package_receipts WHERE package_id = '<PACKAGE_ID>'`), but a file check is often more reliable. BasicTeX's package ID, for example, changes every year (`org.tug.mactex.basictex2026`).

> **Note:** Until the fix from [osquery#9235](https://github.com/osquery/osquery/pull/9235) ships in fleetd, `package_receipts` may not show a newly installed package until fleetd restarts or the host reboots, so the app won't install until then.

**Windows** uses the `programs` table:

```sql
-- Git
SELECT 1 FROM programs WHERE name LIKE 'Git%' AND publisher = 'The Git Development Community';

-- TortoiseGit
SELECT 1 WHERE NOT EXISTS (
  SELECT 1 FROM programs WHERE name LIKE 'Git%' AND publisher = 'The Git Development Community'
) OR EXISTS (
  SELECT 1 FROM programs WHERE name LIKE 'TortoiseGit %' AND publisher = 'TortoiseGit'
);
```

> **Tip:** A name match alone can catch the wrong program. For example, `LIKE 'Git%'` also matches GitHub Desktop. Add a `publisher` filter, or copy the `exists` query from the Fleet-maintained app's [metadata](https://github.com/fleetdm/fleet/tree/main/ee/maintained-apps/outputs).

**Linux** uses the `deb_packages` table on Debian-based hosts. On RPM-based hosts, use `rpm_packages` instead (R's package there is `R-core`):

```sql
-- R
SELECT 1 FROM deb_packages WHERE name = 'r-base-core';

-- RStudio
SELECT 1 WHERE NOT EXISTS (
  SELECT 1 FROM deb_packages WHERE name = 'r-base-core'
) OR EXISTS (
  SELECT 1 FROM deb_packages WHERE name = 'rstudio'
);
```

> **Note:** On Linux, a `.deb` or `.rpm` that declares its dependencies may not need either approach. Fleet's default install scripts use `apt-get` and `dnf`, which install declared dependencies from the host's configured repositories. Use these approaches when the prerequisite isn't declared or isn't in those repositories. RStudio's `.deb`, for example, only suggests R, so `apt-get` installs RStudio without it.

### Add the software and policies in the Fleet UI

1. Add the prerequisite and the app to the same fleet. Go to **Software**, select the fleet, and select **Add software**. Add each item from the **Fleet-maintained**, **App store**, or **Custom package** tab. See [Deploy software](https://fleetdm.com/guides/deploy-software-packages) and [Fleet-maintained apps](https://fleetdm.com/guides/fleet-maintained-apps) for details.
2. Go to **Policies**, select the same fleet, and select **Add policy**.
3. Enter the prerequisite's query, select the platform, and select **Save**. Enter a name like "Windows - Git installed" and select **Save** again.
4. Repeat steps 2 and 3 for the app, using the app's query. Name it like "Windows - TortoiseGit installed".
5. On the **Policies** page, find the prerequisite's policy and select its cell in the **Automations** column.
6. In the **Manage automations** dialog, select **Install software**, choose the prerequisite from the dropdown, and select **Save**.
7. Repeat steps 5 and 6 for the app's policy, choosing the app.

### Add the software and policies with GitOps

In `fleets/fleet-name.yml`, add both software items and both policies. This example installs BasicTeX as a custom package and TeXShop as a Fleet-maintained app on macOS:

```yaml
software:
  packages:
    - path: ../lib/macos/software/basictex.package.yml
  fleet_maintained_apps:
    - slug: texshop/darwin

policies:
  - name: macOS - BasicTeX installed
    platform: darwin
    description: Checks that BasicTeX is installed.
    resolution: Fleet installs BasicTeX automatically.
    query: "SELECT 1 FROM file WHERE path = '/Library/TeX/texbin/pdflatex';"
    install_software:
      package_path: ../lib/macos/software/basictex.package.yml
  - name: macOS - TeXShop installed
    platform: darwin
    description: Checks that TeXShop is installed. Passes until BasicTeX is installed.
    resolution: Fleet installs TeXShop automatically after BasicTeX is installed.
    query: >-
      SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM file WHERE path = '/Library/TeX/texbin/pdflatex')
      OR EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = 'TeXShop');
    install_software:
      fleet_maintained_app_slug: texshop/darwin
```

Use the same shape on Windows and Linux with the matching `platform` (`windows` or `linux`) and query. To install an App Store app on macOS, use `install_software.app_store_id` instead. See the [policies reference](https://fleetdm.com/docs/configuration/yaml-files#policies) for every `install_software` option.

On ARM64 Windows hosts, some Fleet-maintained apps use a separate slug (for example, `tortoisegit-arm64/windows`). Check the [app list](https://github.com/fleetdm/fleet/tree/main/ee/maintained-apps/outputs) for the slug that matches your hosts.

> **Warning:** Don't set `continuous_automations_enabled: true` on the app's policy unless you need it. With it on, Fleet retries the install on every failing result (at most once per policy update interval after a successful install), so it keeps reinstalling if the app installs but the policy query doesn't match what the host reports.

## Option 2: Install the prerequisite from a custom install script

Replace the dependent app's install script with one that installs the prerequisite first, then the app. One policy triggers the whole install.

Before you write the script:

- Custom install scripts are supported for Fleet-maintained apps (macOS and Windows) and custom packages (`.pkg`, `.msi`, `.exe`, `.deb`, `.rpm`, and `.tar.gz`). They aren't supported for App Store apps or script-only packages (`.sh`, `.py`, and `.ps1`).
- The script replaces Fleet's install script for the app. It must include the app's complete install command, not only the prerequisite step. Start from the app's default script: Fleet's [default scripts](https://github.com/fleetdm/fleet/tree/main/pkg/file/scripts) for custom packages, or the app's [metadata on GitHub](https://github.com/fleetdm/fleet/tree/main/ee/maintained-apps/outputs) for Fleet-maintained apps. Copy the whole default script, not only its install command. Default scripts often do more, like stopping the app's running processes, passing installer-specific flags, or retrying on certain exit codes.
- `.tar.gz` packages have no default install script, so you write the app's install steps yourself. For `.exe` packages, the default script needs the installer's silent flag, which varies by installer.
- Fleet only sends the app's installer to the host, at `$INSTALLER_PATH`. The script has to download the prerequisite itself, so the host needs network access to the prerequisite's URL.

> **Warning:** The prerequisite isn't a Fleet-tracked install. Fleet doesn't report its install status, and it can't be uninstalled or patched from Fleet as part of the app. You maintain the script when either installer changes.

### Write the install script

Each script installs the prerequisite only if it's missing, then continues into the app's default install script. If the prerequisite install fails, the script exits with an error, so Fleet reports the app install as failed.

**macOS** (`lib/macos/scripts/texshop-install.sh`) installs BasicTeX before TeXShop:

```sh
#!/bin/sh

if [ ! -e /Library/TeX/texbin/pdflatex ]; then
  TMP_DIR="$(mktemp -d)"
  curl -fsSL "https://mirror.ctan.org/systems/mac/mactex/BasicTeX.pkg" -o "$TMP_DIR/BasicTeX.pkg" || exit 1
  installer -pkg "$TMP_DIR/BasicTeX.pkg" -target / || exit 1
  rm -rf "$TMP_DIR"
fi

# Paste TeXShop's default install script below, without its #! line.
```

**Windows** (`lib/windows/scripts/rstudio-install.ps1`) installs R before RStudio:

```powershell
$rUrl = "https://cloud.r-project.org/bin/windows/base/old/4.6.2/R-4.6.2-win.exe"
$successCodes = @(0, 3010, 1641)

$uninstallKeys = @(
  "HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*",
  "HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*"
)
$rInstalled = Get-ItemProperty $uninstallKeys -ErrorAction SilentlyContinue |
  Where-Object { $_.DisplayName -like "R for Windows *" -and $_.Publisher -eq "R Core Team" }

if (-not $rInstalled) {
  try {
    $ProgressPreference = "SilentlyContinue"
    $rPath = Join-Path $env:TEMP "R-win.exe"
    Invoke-WebRequest -Uri $rUrl -OutFile $rPath -UseBasicParsing
    $r = Start-Process $rPath -ArgumentList "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART" -Wait -PassThru
    Remove-Item $rPath -Force
  } catch {
    Write-Host "Error installing R: $_"
    Exit 1
  }
  if ($successCodes -notcontains $r.ExitCode) { Exit $r.ExitCode }
}

# Paste RStudio's default install script below.
```

The URL pins an R version. CRAN keeps every release at its `old/` path, so the URL keeps working. Update it when you want a newer R. RStudio's default script, from its [metadata](https://github.com/fleetdm/fleet/blob/main/ee/maintained-apps/outputs/rstudio/windows.json), stops running RStudio processes, installs with `/S /allusers`, and retries if setup exits with code 2, so paste all of it.

**Linux** (`lib/linux/scripts/rstudio-install.sh`) installs R before RStudio on Debian-based hosts:

```sh
#!/bin/sh
set -e

apt-get update
apt-get install --assume-yes r-base

# RStudio's default install script (Fleet's default for .deb packages)
apt-get install --assume-yes -f "$INSTALLER_PATH"
```

`r-base` is in Ubuntu's universe repository, which some minimal server images don't enable. On RPM-based hosts, use `dnf install --assumeyes` for both installs and drop `apt-get update`. On RHEL, R comes from EPEL as the `R` package.

### Add the script and policy in the Fleet UI

1. Go to **Software**, select the fleet, and select **Add software**.
2. To add a Fleet-maintained app, select the app on the **Fleet-maintained** tab. To add a custom package, select the **Custom package** tab and choose the file.
3. Select **Advanced options**, replace the contents of the **Install script** field with your script, and select **Add software**.
4. Go to **Policies**, select the same fleet, and select **Add policy**.
5. Enter a query that passes when the app is installed, for example `SELECT 1 FROM programs WHERE name = 'RStudio' AND publisher = 'Posit Software';` on Windows. Select the platform and select **Save**, then name the policy and select **Save** again.
6. In the **Automations** column, select the policy's cell. In the **Manage automations** dialog, select **Install software**, choose the app from the dropdown, and select **Save**.

To change the script on software you already added, go to the software's details page, select the edit icon next to the package in the **Library** section, and open **Advanced options**.

### Add the script and policy with GitOps

Save the script in your repository. For a Fleet-maintained app, set `install_script.path` on the app in `fleets/fleet-name.yml`, then point a policy at it:

```yaml
software:
  fleet_maintained_apps:
    - slug: rstudio/windows
      install_script:
        path: ../lib/windows/scripts/rstudio-install.ps1

policies:
  - name: Windows - RStudio installed
    platform: windows
    description: Checks that RStudio is installed.
    resolution: Fleet installs R and RStudio automatically.
    query: "SELECT 1 FROM programs WHERE name = 'RStudio' AND publisher = 'Posit Software';"
    install_software:
      fleet_maintained_app_slug: rstudio/windows
```

For a custom package, set `install_script.path` in the package YAML file instead:

```yaml
# lib/linux/software/rstudio.package.yml
- url: https://download1.rstudio.org/electron/jammy/amd64/rstudio-2026.11.1-204-amd64.deb
  install_script:
    path: ../scripts/rstudio-install.sh
```

Then reference the package from a policy with `install_software.package_path`. See the [software reference](https://fleetdm.com/docs/configuration/yaml-files#software) for every install script option.

## Verify

1. In Fleet, go to **Hosts** and select a host in scope.
2. Select the **Policies** tab and confirm the policies show as passing after the next policy run.
3. Select the **Software** tab and confirm both the prerequisite and the app appear in inventory.
4. With Option 1, select the **Details** tab and, in the **Activity** card's **Past** tab, confirm the prerequisite install ran before the app install.

## Troubleshoot

**The app never installs (Option 1)**

Confirm the prerequisite actually installed and appears in the host's software inventory. The app's policy only fails once the prerequisite's name in the query matches what the host reports. Run the prerequisite part of the app's query as a live report against the host to check.

**The app's policy fails on hosts without the prerequisite (Option 1)**

The `NOT EXISTS` part of the query isn't matching. Check that the prerequisite query in the app's policy is identical to the prerequisite's own policy query.

**The install fails with a download error (Option 2)**

The host can't reach the prerequisite's URL. Confirm the URL is reachable from the host's network without authentication, or host the prerequisite somewhere the host can reach.

**The app installed but the prerequisite didn't (Option 2)**

The script's "already installed" check returned a false positive. Run the check on its own on the host (the file check on macOS, or the registry lookup on Windows) and tighten the path, name, or publisher.

## Further reading

- [Automatically install software](https://fleetdm.com/guides/automatic-software-install-in-fleet)
- [Deploy software](https://fleetdm.com/guides/deploy-software-packages)
- [GitOps policies reference](https://fleetdm.com/docs/configuration/yaml-files#policies)

<meta name="articleTitle" value="Install dependent software in order with policy automations">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-12-02">
<meta name="description" value="Install a prerequisite before the app that depends on it on macOS, Windows, and Linux using gated policies or a custom install script.">
