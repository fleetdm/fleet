# Manage Dell PCs with Fleet

The BIOS is the small program built into a PC that wakes everything up when you press the power button. It runs before Windows or Linux, and before your EDR (the security software watching for attacks), so if there's a hole in it, every security tool you bought is sitting on top of that hole. That's why Dell ships its own tools for updating the BIOS, locking down its settings, and checking that nobody has tampered with it.

I took the question of what happens to Dell's Intune integrations after you leave Intune on a long walk with Claude, and the answer was simpler than I expected. Those integrations come down to installing Dell's tools, running them with a script, and running them again whenever a PC falls behind or a setting gets changed back. Nothing about that needs Intune. Fleet does the same thing with software, scripts, and policies, on Linux as well as Windows.

![Walking and running distance for November, peaking at 16.7 miles on November 22](../website/assets/images/articles/walking-and-running-distance-november-585x711@2x.jpg)

In my defense, firmware is a big topic (see November 22).

## Prerequisites

- Fleet Premium, for policy automations.
- Hosts enrolled with fleetd, with [scripts enabled](https://fleetdm.com/guides/scripts), in a fleet. (Automations don't work on policies for "All fleets".)
- If your Dell PCs have a BIOS admin password, a custom variable named `BIOS_PASSWORD`. Add it in **Controls** > **Variables** before you upload any scripts, because Fleet won't save a script that mentions a variable it hasn't heard of.

> **Note:** Managing BIOS settings is coming to Fleet soon ([#60037](https://github.com/fleetdm/fleet/issues/60037)). For now, one [custom variable](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles) holds the same password for every PC. It still keeps the password out of your scripts and Git. Fleet already runs in production on Dell hardware in healthcare, finance, and government, and this hasn't been a blocker there. If you'd like to talk through your setup, [reach out](https://fleetdm.com/support).

> **Warning:** Don't use these scripts on hosts where Fleet sets the BIOS password (**Controls** > **OS settings** > **Passwords** > **Windows** > **Turn on and escrow BIOS password**). Fleet sets a different BIOS password on each of those hosts, so the shared `BIOS_PASSWORD` won't match and the scripts will fail.


## Step 1: Label your Dell PCs

Everything below should only touch Dells, so start by rounding them up. A label is a group of hosts that match a query. Go to **Hosts**, click **Filter by platform or label**, then **Add label**. Name it Dell and use this query:

```sql
SELECT 1 FROM system_info WHERE hardware_vendor LIKE 'Dell%';
```

## Step 2: Install Dell's tools

Two Dell tools do most of the work. [Dell Command | Update](https://www.dell.com/support/manuals/en-us/command-update/dcu_rg/dell-command-update-cli-commands?guid=guid-92619086-5f7c-4a05-bce2-0d560c15e8ed&lang=en-us) fetches BIOS, firmware, and driver updates, and [Dell Command | Configure](https://www.dell.com/support/manuals/en-us/command-configure/dcc_5.x_ref_guide/) (`cctk` on the command line) changes BIOS settings.

Dell Command | Update is a Fleet-maintained app, which means Fleet packages it for you. Go to **Software**, click **Add software**, and add **Dell Command Update** for Windows, targeting the **Dell** label. Dell Command | Configure isn't Fleet-maintained, so download it from Dell and add it under **Software** > **Add software** > **Custom package**, also targeting **Dell**.

Adding an app to Fleet doesn't install it anywhere, so each tool also needs a policy. A policy is a yes-or-no question Fleet asks every host about once an hour, and this one asks whether Dell Command | Update is installed. Go to **Policies**, click **Add policy**, and use the query below. When you save it, and every policy after it, set **Target** to **Custom** and check **Dell** so only Dells get asked.

```sql
SELECT 1 FROM programs WHERE name LIKE 'Dell Command %Update' AND publisher = 'Dell Inc.';
```

Then, on the **Policies** page, click the policy's **Automation** column, choose **Install software** from the **Automation** dropdown, pick **Dell Command Update**, and click **Save**. Any Dell that answers "no" gets it.

Dell Command | Configure needs the same kind of policy and the same **Install software** automation, this time picking Dell Command | Configure. Rather than guess at the name Windows lists it under, copy the name Fleet shows for it on the **Software** page, or check a live report (a one-off question your hosts answer right away) of `SELECT name, publisher FROM programs WHERE publisher = 'Dell Inc.';`.

## Step 3: Keep the BIOS, firmware, and drivers up to date

Dell ships BIOS updates for each model, and Dell Command | Update knows where to find them, so your job is to tell it when to go looking. Go to **Controls** > **Scripts** and upload `dell-update-bios-firmware-drivers.ps1`:

```powershell
$dcu = "${env:ProgramFiles(x86)}\Dell\CommandUpdate\dcu-cli.exe"
if (-not (Test-Path $dcu)) { $dcu = "$env:ProgramFiles\Dell\CommandUpdate\dcu-cli.exe" }
if (-not (Test-Path $dcu)) { Write-Output 'Dell Command | Update not installed'; exit 1 }

& $dcu /applyUpdates -silent -reboot=disable -autoSuspendBitLocker=enable `
  -updateType=bios,firmware,driver -outputLog=C:\ProgramData\Dell\dcu-apply.log
$code = $LASTEXITCODE

# 0 = success, 1 = restart required, 5 = restart pending, 500 = no updates
if ($code -in 0, 1, 5, 500) { exit 0 }
exit $code
```

BitLocker can ask for its recovery key after a BIOS update, which is a rough way to start a Monday, so `-autoSuspendBitLocker=enable` has it sit out the next restart. Dell's guide notes that with this option, a BIOS update restarts the PC on its own to finish, even with `-reboot=disable`, so give your users a heads-up. The log goes under `C:\ProgramData\Dell` because Dell Command | Update won't write logs to `C:\Windows` or `C:\Program Files`. Add `-updateSeverity=security,critical` if you only want the urgent stuff, and see Dell's [CLI reference](https://www.dell.com/support/manuals/en-us/command-update/dcu_rg/command-line-interface-error-codes?guid=guid-fbb96b06-4603-423a-baec-cbf5963d8948&lang=en-us) for the other exit codes.

To see which PCs have fallen behind, start with a live report that lists each PC's model and BIOS version:

```sql
SELECT s.hardware_model, p.version, p.date FROM system_info s, platform_info p;
```

Then add one policy per model. Each policy is about one model. A PC of that model passes if its BIOS is X.Y.Z or newer, and every other PC passes automatically. Copy the model name from the live report and the minimum version from Dell's support page, exactly as written:

```sql
SELECT 1 FROM system_info s, platform_info p
WHERE s.hardware_model != 'YOUR-MODEL'
   OR version_compare(p.version, 'X.Y.Z') >= 0;
```

Fleet doesn't track Dell's latest BIOS for each model, so this policy is only as current as the version you type in. Bump it when Dell ships a new one, and if that turns into a chore, [talk to us](https://fleetdm.com/support).

Set each BIOS policy's automation to **Run script** with `dell-update-bios-firmware-drivers.ps1`. Fleet runs it when a host starts failing and tries up to three times. Driver and firmware updates that need a restart finish the next time the user restarts. BIOS updates restart the PC themselves, as noted above.

> **Note:** Fleet stops a script after 5 minutes by default, and BIOS downloads can take longer. Raise [`script_execution_timeout`](https://fleetdm.com/docs/configuration/agent-configuration#script-execution-timeout) in the fleet's agent options, for example to `1800` seconds.

## Step 4: Lock down BIOS settings

BIOS settings decide what a PC trusts and what it's willing to start from, so a few of them are worth pinning down. Upload `dell-bios-security-settings.ps1`:

```powershell
$cctk = "${env:ProgramFiles(x86)}\Dell\Command Configure\X86_64\cctk.exe"
if (-not (Test-Path $cctk)) { Write-Output 'Dell Command | Configure not installed'; exit 1 }
$pw = '$FLEET_SECRET_BIOS_PASSWORD'

$failed = 0
foreach ($s in '--SecureBoot=Enabled', '--TpmSecurity=Enabled', '--Virtualization=Enabled',
               '--VtForDirectIo=Enabled', '--UefiNwStack=Disabled',
               '--UefiBootPathSecurity=AlwaysExceptInternalHdd') {
  & $cctk $s "--ValSetupPwd=$pw"
  if ($LASTEXITCODE -ne 0) { Write-Output "$s -> $LASTEXITCODE"; $failed = 1 }
}
exit $failed
```

`$FLEET_SECRET_BIOS_PASSWORD` is the `BIOS_PASSWORD` variable from the prerequisites. Scripts refer to custom variables with a `FLEET_SECRET_` prefix, and Fleet fills in the real password before the script reaches the PC. If you don't use a BIOS password, drop `$pw` and `--ValSetupPwd`.

The script turns on Secure Boot (only trusted, signed software gets to start the PC), the TPM (a tiny chip that guards encryption keys), and virtualization. It also turns off PXE boot, which starts the PC from the network. It sets one option at a time, so an option one model doesn't have won't stop the rest, and the script output names any option that failed.

The script leaves TPM activation alone. Dell only lets `cctk` activate a TPM that nothing has taken ownership of yet, and Windows owns it on any PC that's in use.

Turning on Secure Boot can leave a PC unable to start if it boots in legacy (BIOS) mode, or if it runs Linux with unsigned drivers. Try the script on one PC of each model before you attach it to a policy.

Dell Command | Configure has no single option for USB boot, so `--UefiBootPathSecurity=AlwaysExceptInternalHdd` asks for the BIOS admin password before booting from anything but the internal drive. A stranger with a USB stick gets a password prompt and not much else. For other settings worth turning on, see Dell's [security profile](https://www.dell.com/support/manuals/en-us/command-configure/dcc_5.x_ref_guide/security-profile?guid=guid-66ba0e99-ad94-42f0-a162-00a673fd138e).

To check each setting, add a policy. On Dells from 2018 on, [`wmi_bios_info`](https://fleetdm.com/tables/wmi_bios_info) reads BIOS settings by the same names `cctk` uses:

```sql
SELECT 1 FROM wmi_bios_info WHERE name = 'UefiNwStack' AND value = 'Disabled';
```

Older Dells, and any Dell with Dell Command | Monitor installed, use a different set of names, so run `SELECT name, value FROM wmi_bios_info;` as a live report on one PC of each model first. Secure Boot and the TPM have their own tables:

```sql
SELECT 1 FROM secureboot WHERE secure_boot = 1;
```

```sql
SELECT 1 FROM tpm_info WHERE enabled = 1 AND activated = 1;
```

Set these policies' automation to **Run script** with `dell-bios-security-settings.ps1`. If someone flips a setting, the policy fails at the next check and Fleet flips it back. The BIOS password keeps them from flipping it in the first place, so use both.

## Step 5: Check Dell Trusted Device BIOS verification

[Dell Trusted Device](https://www.dell.com/support/kbdoc/en-us/000130811/how-to-run-bios-verification-using-dell-trusted-device) compares the BIOS on the PC with a known-good copy on Dell's servers. It reports through WMI, Windows' catalog of system details. Fleet policies can't read that part of WMI yet ([#59971](https://github.com/fleetdm/fleet/issues/59971), and [tell us](https://fleetdm.com/support) if you need it), so you'll check with a script instead.

For Dell Trusted Device 2.1 through 6.0, upload `dell-trusted-device-bios-verification.ps1`:

```powershell
$exe = "$env:ProgramFiles\Dell\TrustedDevice\Dell.SecurityCenter.Agent.Console.exe"
if (-not (Test-Path $exe)) { Write-Output 'Dell Trusted Device console not found'; exit 1 }

# 0 = passed, 1 = failed, 2 = result tampered with, 7 = Dell's server unavailable
& $exe -headless
exit $LASTEXITCODE
```

Dell deprecated this console in 6.1. On newer versions, download the Trusted Device Agent Scripts from [Dell](https://www.dell.com/support/home/en-us/product-support/product/trusted-device/drivers) and upload `Get-TrustedDeviceResults.ps1`. It's the [same script Dell gives Intune customers](https://www.dell.com/support/kbdoc/en-us/000222830/capture-dell-trusted-device-telemetry-with-microsoft-intune). Dell built it for Intune's compliance checks: it reports the results, and Intune decides whether they pass using the `TrustedDeviceComplianceRules.json` beside it. So don't count on it failing when verification fails. Read its output, or add a few lines that `exit 1` when a result breaks those rules.

To check every Dell at once, filter **Hosts** by the **Dell** label, select them all, click **Run script**, and choose **Run now** or **Schedule for later**. With the 2.1 through 6.0 script, a failed verification shows up as a failed script run.

## Step 6: Do the same on Linux

Dell Command | Update and Dell Trusted Device are Windows-only, but Dell still looks after Linux. It [publishes BIOS updates](https://www.dell.com/support/kbdoc/en-us/000122025/how-to-update-firmware-under-linux) to the [Linux Vendor Firmware Service](https://fwupd.org/), a public library of firmware, and [fwupd](https://fwupd.github.io/libfwupdplugin/fwupdmgr.html) installs them.

Dell Command | Configure also has a [Linux version](https://www.dell.com/support/manuals/en-us/command-configure/dcc_5.x_ig/installing-dell-command-configure-on-linux-systems?guid=guid-9d3f8b53-abb4-4d54-9049-b1e0bfbfc100&lang=en-us) for RHEL 8 and 9 and Ubuntu 20.04, 22.04, and 24.04. Add it as a custom package with its own "installed" policy, as on Windows, taking the package name from the **Software** page.

A policy runs one script, and PowerShell won't run on Linux, so Linux gets its own copies of the policies. For updates, make a Linux copy of the BIOS version policy from step 3 and attach `linux-update-firmware.sh`:

```bash
#!/bin/bash
fwupdmgr refresh
fwupdmgr update --assume-yes --no-reboot-check
rc=$?
# 2 = nothing to do
[ "$rc" -eq 2 ] && exit 0
exit "$rc"
```

For settings, upload `dell-bios-security-settings.sh`, which sets the same options as the Windows script:

```bash
#!/bin/bash
cctk=/opt/dell/dcc/cctk
[ -x "$cctk" ] || { echo 'Dell Command | Configure not installed'; exit 1; }
pw='$FLEET_SECRET_BIOS_PASSWORD'

failed=0
for s in --SecureBoot=Enabled --TpmSecurity=Enabled --Virtualization=Enabled \
         --VtForDirectIo=Enabled --UefiNwStack=Disabled \
         --UefiBootPathSecurity=AlwaysExceptInternalHdd; do
  "$cctk" "$s" "--ValSetupPwd=$pw" || { echo "$s failed"; failed=1; }
done
exit "$failed"
```

Attach it to Linux copies of the step 4 policies. Those read settings through the kernel's [`dell-wmi-sysman`](https://kernel.org/doc/Documentation/ABI/testing/sysfs-class-firmware-attributes) driver, which shows each BIOS setting as a small file for `file_lines` to read, like this one:

```sql
SELECT 1 FROM file_lines
WHERE path = '/sys/class/firmware-attributes/dell-wmi-sysman/attributes/UefiNwStack/current_value'
  AND line = 'Disabled';
```

The `secureboot` policy works on Linux as-is.

For a wider check, run `fwupdmgr security --json` as a script. It returns fwupd's [Host Security ID](https://fwupd.github.io/libfwupdplugin/hsi.html), a report card for firmware protections from HSI:0 (insecure) to HSI:4 (secure).

## Treat a surprise BitLocker prompt as a signal

None of this replaces disk encryption, so [keep enforcing it](https://fleetdm.com/guides/enforce-disk-encryption). The two even back each other up. A BitLocker recovery prompt nobody expected can be the first sign that something in the boot chain changed. Before the help desk reads out a recovery key, have them look the host up in Fleet for a Secure Boot change, a failed BIOS verification, or a recent BIOS update. If nothing explains it, dig in before unlocking.

The BIOS will still be the first thing to run when someone presses the power button, ahead of Windows, Linux, and every security tool you bought. But now Fleet checks on it every hour.

## Manage it with GitOps

If you manage Fleet as code, the label goes in the `labels` list in `default.yml`:

```yaml
labels:
  - name: Dell
    query: SELECT 1 FROM system_info WHERE hardware_vendor LIKE 'Dell%';
    label_membership_type: dynamic
```

Keep the labels you already have in that list, since GitOps removes labels that aren't listed. Everything else goes in a fleet file, the YAML file for one fleet. Any script a policy runs must also be listed under `controls.scripts`. GitOps clears any top-level key a fleet file leaves out, such as `reports` or `settings`, so merge this into your existing file instead of replacing it. Here's a start on `fleets/workstations.yml`. The remaining Windows and Linux policies follow the same shape.

```yaml
name: Workstations
agent_options:
  script_execution_timeout: 1800
  # ...the rest of this fleet's agent options
controls:
  scripts:
    - path: ../lib/windows/scripts/dell-update-bios-firmware-drivers.ps1
    - path: ../lib/windows/scripts/dell-bios-security-settings.ps1
    - path: ../lib/linux/scripts/linux-update-firmware.sh
    - path: ../lib/linux/scripts/dell-bios-security-settings.sh
software:
  fleet_maintained_apps:
    - slug: dell-command-update/windows
      labels_include_any:
        - Dell
policies:
  - name: Dell - Dell Command | Update is installed
    platform: windows
    query: SELECT 1 FROM programs WHERE name LIKE 'Dell Command %Update' AND publisher = 'Dell Inc.';
    labels_include_any:
      - Dell
    install_software:
      fleet_maintained_app_slug: dell-command-update/windows
  - name: Dell - BIOS is up to date
    platform: windows
    query: SELECT 1 FROM system_info s, platform_info p WHERE s.hardware_model != 'YOUR-MODEL' OR version_compare(p.version, 'X.Y.Z') >= 0;
    labels_include_any:
      - Dell
    run_script:
      path: ../lib/windows/scripts/dell-update-bios-firmware-drivers.ps1
  - name: Dell - UEFI network boot is off
    platform: windows
    query: SELECT 1 FROM wmi_bios_info WHERE name = 'UefiNwStack' AND value = 'Disabled';
    labels_include_any:
      - Dell
    run_script:
      path: ../lib/windows/scripts/dell-bios-security-settings.ps1
  - name: Dell Linux - Secure Boot is on
    platform: linux
    query: SELECT 1 FROM secureboot WHERE secure_boot = 1;
    labels_include_any:
      - Dell
    run_script:
      path: ../lib/linux/scripts/dell-bios-security-settings.sh
# ...plus any other keys your fleet file already has
```

Store the BIOS password as a GitHub or GitLab secret named `FLEET_SECRET_BIOS_PASSWORD` and pass it to your GitOps workflow, as described in [Custom variables](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles).

## Further reading

If you're coming from Intune, these are the Dell integrations this guide stands in for:

- [Dell Command | Update with Microsoft Intune](https://www.dell.com/support/manuals/en-us/command-update/admx_rg/using-microsoft-intune?guid=guid-8e1f9749-35cc-46cd-82cd-bc9576b32575&lang=en-us)
- [Dell Command | Endpoint Configure for Microsoft Intune](https://www.dell.com/support/kbdoc/en-us/000214308/dell-command-endpoint-configure-for-microsoft-intune)
- [Capture Dell Trusted Device telemetry with Microsoft Intune](https://www.dell.com/support/kbdoc/en-us/000222830/capture-dell-trusted-device-telemetry-with-microsoft-intune)

None of this needs Windows Autopilot or Entra. For new PCs, see [Windows zero touch without Entra or Autopilot](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot), and if you're wondering what it costs to drop Microsoft 365 E3 altogether, we [priced it out](https://fleetdm.com/articles/leaving-e3-entirely). Got [HP](https://fleetdm.com/guides/manage-hp-pcs-with-fleet) or [Lenovo](https://fleetdm.com/guides/manage-lenovo-pcs-with-fleet) PCs too? They have guides of their own.

If you're a Fleet customer, we can help you get this set up quickly as part of your Fast Track. Either way, if you run into any trouble, let us know. We're happy to help, and there's a friendly community of kind people who are happy to help too: [get support](https://fleetdm.com/support).

<meta name="articleTitle" value="Manage Dell PCs with Fleet">
<meta name="authorFullName" value="Mike McNeil">
<meta name="authorGitHubUsername" value="mikermcneil">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-11-27">
<meta name="description" value="Update the BIOS, lock down settings, and check Dell Trusted Device on Windows and Linux with Fleet, no Intune required.">
