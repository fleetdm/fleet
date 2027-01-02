# Deploy the Smallstep agent on Windows with Fleet

Fleet's built-in Smallstep certificate authority integration currently covers macOS, iOS, and iPadOS only. Until Fleet adds native Smallstep support for Windows, you can bring Windows hosts into the same Smallstep team by deploying the Smallstep agent directly, using Fleet's software and scripts features. The agent registers with Smallstep using TPM attestation, so no certificate authority setup is required in Fleet.

## Prerequisites

Check these before you start:

- A Smallstep team with Pro features enabled.
- Windows hosts enrolled in Fleet's MDM, with a TPM, running Windows 10 or later Pro or Enterprise (Windows Home isn't supported).
- Devices that can reach `smallstep.com`, `api.smallstep.com`, `gateway.smallstep.com`, `control.infra.smallstep.com`, `*.<team-slug>.ca.smallstep.com`, `auth.smallstep.com`, `att.smallstep.com`, and `tel.smallstep.com`.
- A Fleet API token for an [API-only user](https://fleetdm.com/guides/fleetctl#create-api-only-user). The default **Observer** role is enough for Smallstep's device sync.

## Deploy the osquery extension

Smallstep's osquery extension adds the `smallstep_enrollment` table that the report in the next section reads.

> **Note:** The extension is only available on Smallstep's edge channel, and Smallstep describes its MSI as a work in progress. Test it on one Windows host before you deploy it more widely.

1. Download the `step-agent-osquery` MSI for your architecture from the edge channel on [Smallstep's releases](https://releases.smallstep.com).
2. In Fleet, go to **Software**, select **Add software > Custom package**, and upload the MSI.
3. Install it on a Windows test host.
4. Check whether your [agent options](https://fleetdm.com/docs/configuration/agent-configuration#options-and-command-line-flags) include `command_line_flags`. For hosts in a fleet, go to **Settings > Fleets**, select the fleet, and select **Agent options**. For hosts with no fleet, go to **Settings > Organization settings > Agent options**. If they don't include it, skip to step 6.
5. If they include it, Fleet replaces the osquery flags on the host, including the one that loads the extension. Confirm that `C:\Program Files\Orbit\extensions-smallstep.load` exists on the host, then add `extensions_autoload` alongside the flags you already set:

   ```yaml
   command_line_flags:
     extensions_autoload: C:\Program Files\Orbit\extensions-smallstep.load
   ```

6. On the test host, restart fleetd from PowerShell as an administrator:

   ```powershell
   Restart-Service "Fleet osquery"
   ```

7. In Fleet, run `SELECT * FROM smallstep_enrollment;` as a live report on the test host and confirm it returns a row.

> **Warning:** `command_line_flags` applies to every host in the fleet, so only add this path in a Windows-only fleet. If `extensions_autoload` is already set, make sure the extensions it loads still load after your change. You can't combine `extensions_autoload` with the `extensions` key.

See [deploying custom osquery extensions in Fleet](https://fleetdm.com/guides/deploying-custom-osquery-extensions-in-fleet-a-step-by-step-guide) for more detail and troubleshooting.

## Create a Smallstep enrollment report in Fleet

Smallstep reads this report during device sync to pull in device identity details alongside Fleet's standard inventory.

1. Go to **Reports** and select **Add report**.
2. Enter the query:

   ```sql
   SELECT * FROM smallstep_enrollment;
   ```

3. In the save modal, name the report (for example, "Smallstep enrollment"), set **Interval** to **Every hour**, and set **Target** to **Windows** and **All hosts**.
4. Select **Save**, then note the report's numeric ID. You'll need it in the next step.

> **Note:** `smallstep_enrollment` is provided by Smallstep's osquery extension. On hosts without the extension, the report fails with `no such table: smallstep_enrollment`.

## Connect Fleet to Smallstep

1. In the Smallstep console, go to **Settings > Device Management**.
2. Under **Available Providers**, find **Fleet** and select **Connect**.
3. Fill in **API Base URL** (your Fleet server address), **API Token** (from Prerequisites), and **Enrollment Query ID** (the report ID from the previous step). Add a **Name/Alias** if you want one.
4. Select **Connect MDM**.
5. Go to **Certificate Manager > Authorities**, select the Smallstep Agents authority, and copy its SHA-256 root fingerprint. You'll need it in the next step.

Smallstep syncs device inventory from Fleet periodically. It can only match a host after the enrollment report has a row for it, and the report runs hourly.

## Configure the agent with a Fleet script

The Windows Smallstep agent reads its team and certificate authority from the registry, at `HKLM:\Software\Policies\Smallstep`. Fleet doesn't manage the registry directly, so a script sets these values before the agent starts.

1. Save the following as `smallstep-agent-config.ps1`, replacing `<team-slug>` and `<agents-authority-root-sha256-fingerprint>` with your team slug (**Settings > Team** in Smallstep) and the fingerprint you copied in the previous step:

   ```powershell
   $RegistryPath = "HKLM:\Software\Policies\Smallstep"
   if (-not (Test-Path $RegistryPath)) {
       New-Item -Path $RegistryPath -Force | Out-Null
   }
   Set-ItemProperty -Path $RegistryPath -Name "TeamSlug" -Value "<team-slug>"
   Set-ItemProperty -Path $RegistryPath -Name "CAFingerprint" -Value "<agents-authority-root-sha256-fingerprint>"
   ```

   Enter the fingerprint without colons. With colons, the agent can't find the certificate and fails to enroll.

2. In Fleet, go to **Controls > Scripts** and select **Add script**.
3. Upload `smallstep-agent-config.ps1`, then [run the script](https://fleetdm.com/guides/scripts) on your Windows hosts.

> **Note:** To keep these registry values in place if something resets them, pair this script with a [policy automation](https://fleetdm.com/guides/policy-automation-run-script) that checks for the registry key and reruns the script when it's missing.

## Sync the enrollment report to Smallstep

Confirm Smallstep has each host's identity before you deploy the agent. Without it, the agent can't attest.

1. In Fleet, open the Smallstep enrollment report and confirm it has a row for the host. The report runs on the interval you set, so the first row might not appear right away.
2. In the Smallstep console, go to **Settings > Device Management** and select **Sync** on your Fleet connection. The sync may be queued until the next scheduled sync.

## Deploy the Smallstep agent with Fleet software

1. Download the agent installer for your architecture: [x64](https://packages.smallstep.com/stable/windows/step-agent_amd64_latest.msi) or [arm64](https://packages.smallstep.com/stable/windows/step-agent_arm64_latest.msi). Earlier versions are available at [releases.smallstep.com](https://releases.smallstep.com).
2. In Fleet, go to **Software**, select **Add software > Custom package**, and upload the MSI.
3. Scope the install to your Windows hosts.

On startup, the agent reads the registry values that the script set, then attests with the host's TPM. Smallstep matches that attestation to the device inventory synced from Fleet.

In the Smallstep console, go to **Devices**. Approve the host if it's pending. Automatic approval depends on your team's enrollment policy.

## Optional: approve devices automatically

To skip manual approval, add `Fleet` to `autoApproveSources` in your team's device enrollment policy. This isn't exposed in the Smallstep console, so use the [device enrollment policy API](https://gateway.smallstep.com/v2026-05-01/operations/PutDeviceEnrollmentPolicy) with a token scoped to `get-device-enrollment-policy` and `put-device-enrollment-policy`.

> **Warning:** The update replaces the whole policy. Any source you leave out is removed, so always start from the policy you fetched.

Fetch the current policy and save it to a file:

```bash
curl -s --request GET \
  --url https://gateway.smallstep.com/api/device-enrollment-policy \
  --header "Authorization: Bearer $SMALLSTEP_API_TOKEN" \
  --header 'Accept: application/json' \
  --header 'x-smallstep-api-version: 2026-05-01' \
  --output policy.json
```

Open `policy.json`. If `Fleet` is already in `autoApproveSources`, you're done. Otherwise:

1. Add `Fleet` to `autoApproveSources`, and to `allowedSources` if it isn't there. Keep every source that's already listed.
2. Delete the `updatedAt` field if it's present. It's read-only.
3. Save the file, then submit it:

```bash
curl -s --request PUT \
  --url https://gateway.smallstep.com/api/device-enrollment-policy \
  --header "Authorization: Bearer $SMALLSTEP_API_TOKEN" \
  --header 'Accept: application/json' \
  --header 'Content-Type: application/json' \
  --header 'x-smallstep-api-version: 2026-05-01' \
  --data @policy.json
```

## Verify

On a Fleet-enrolled Windows test host:

1. Confirm the registry values were written:

   ```powershell
   Get-ItemProperty -Path HKLM:\Software\Policies\Smallstep
   ```

2. Confirm the agent service is running:

   ```powershell
   sc.exe query "Smallstep Agent"
   ```

   Include the `.exe`. In Windows PowerShell, `sc` is an alias for `Set-Content`.

3. In the Smallstep console, go to **Devices** and confirm the host shows an **Enrolled At** timestamp.
4. In the Smallstep console, go to **Certificate Manager > Inventory** and confirm a freshly issued certificate matching the device.

## Troubleshoot

**Host stays pending in the Smallstep console**

Approve the host in the Smallstep console. Automatic approval depends on your team's enrollment policy. To change the policy, see [Optional: approve devices automatically](https://fleetdm.com/guides/deploy-smallstep-agent-on-windows-with-fleet#optional-approve-devices-automatically).

**Registry values are empty or missing**

Confirm the script ran successfully on the host. Check **Controls > Scripts** in Fleet for the run's status and output, and rerun it if needed.

**Agent service isn't running**

Confirm the software install succeeded on the host's **Software** tab in Fleet. If the install succeeded but the service won't start, check these places on the host for the underlying error:

- **Event Viewer > Windows Logs > Application**
- **Event Viewer > Windows Logs > System**
- `C:\ProgramData\Smallstep\logs\step-agent-system.log`

**Agent log shows `failed attesting AK ... 404 Not Found`**

Smallstep can't match the agent to a device yet. The host can already appear in **Devices** and still return this error.

1. Verify that the enrollment report has a current row with the host's TPM endorsement key fingerprint (`tpm_ek_fingerprint`).
2. In the Smallstep console, select **Sync** on the Fleet connection. The sync may be queued until the next scheduled sync.
3. Approve the host if it's pending.

To see why attestation fails, go to **Audit** in the Smallstep console and filter to **Attestation**. For example, "unknown endorsement key" means Smallstep hasn't matched the host's TPM to a synced device.

The service stops with this error, then retries and connects once Smallstep has the device's identity.

**Agent log shows `root certificate with fingerprint ... was not found`**

The `CAFingerprint` registry value doesn't match the Smallstep Agents authority's root fingerprint. Check that it's the right fingerprint and has no colons. Correct the script and run it again, then restart the agent from PowerShell as an administrator:

```powershell
Restart-Service "Smallstep Agent"
```

## Further reading

- [Connect Fleet DM to Smallstep](https://smallstep.com/docs/tutorials/connect-fleet-dm-to-smallstep/): Smallstep's own tutorial, covering macOS and Linux in addition to Windows.
- [Deploy the Smallstep agent on macOS with Fleet](https://fleetdm.com/guides/deploy-smallstep-agent-on-macos-with-fleet)
- [Deploy the Smallstep agent on Linux with Fleet](https://fleetdm.com/guides/deploy-smallstep-agent-on-linux-with-fleet)
- [Deploying custom osquery extensions in Fleet](https://fleetdm.com/guides/deploying-custom-osquery-extensions-in-fleet-a-step-by-step-guide)
- [fleetdm/fleet#48925](https://github.com/fleetdm/fleet/issues/48925): tracks native Smallstep SCEP proxy support for Windows.

<meta name="articleTitle" value="Deploy the Smallstep agent on Windows with Fleet">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="publishedOn" value="YYYY-MM-DD">
<meta name="category" value="guides">
<meta name="description" value="Deploy and register the Smallstep agent on Windows hosts using Fleet's software and scripts features.">
