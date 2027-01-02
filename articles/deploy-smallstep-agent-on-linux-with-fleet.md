# Deploy the Smallstep agent on Linux with Fleet

If you use Smallstep as your certificate authority, you can deploy the Smallstep agent to your Linux hosts through Fleet. Linux doesn't support MDM configuration profiles, so there's no certificate authority to configure in Fleet here: the agent registers directly with your Smallstep team using TPM attestation.

## Prerequisites

Check these before you start:

- A Smallstep team with Pro features enabled.
- Linux hosts enrolled in Fleet, with a TPM.
- Devices that can reach `smallstep.com`, `api.smallstep.com`, `gateway.smallstep.com`, `control.infra.smallstep.com`, `*.<team-slug>.ca.smallstep.com`, `auth.smallstep.com`, `att.smallstep.com`, and `tel.smallstep.com`.
- A Fleet API token for an [API-only user](https://fleetdm.com/guides/fleetctl#create-api-only-user). The default **Observer** role is enough for Smallstep's device sync.

## Deploy the osquery extension

Smallstep's osquery extension adds the `smallstep_enrollment` table, which includes the host's TPM endorsement key. Smallstep uses it to identify the host, so hosts without the extension can't enroll with this setup.

> **Note:** The extension is only available on Smallstep's edge channel.

1. Download the `step-agent-osquery` package for your distribution and architecture from the edge channel on [Smallstep's releases](https://releases.smallstep.com).
2. In Fleet, go to **Software**, select **Add software > Custom package**, and upload the package.
3. Enable **Deploy**, then select **Add software**.

Fleet creates a policy that automatically triggers installation on hosts that don't have the package yet. This policy has no minimum version requirement; to force a newer version onto hosts, edit the policy to add a condition like `and version >= '0.65.1-1'`. See [deploying custom osquery extensions in Fleet](https://fleetdm.com/guides/deploying-custom-osquery-extensions-in-fleet-a-step-by-step-guide) for more detail and troubleshooting.

## Create a Smallstep enrollment report in Fleet

Smallstep reads this report during device sync to pull in the TPM endorsement key and other enrollment details alongside Fleet's standard inventory.

1. Go to **Reports** and select **Add report**.
2. Enter the query:

   ```sql
   SELECT * FROM smallstep_enrollment;
   ```

3. In the save modal, name the report (for example, "Smallstep enrollment"), set **Interval** to **Every hour**, and set **Target** to **Linux** and **All hosts**.
4. Select **Save**, then note the report's numeric ID. You'll need it in the next step.

> **Note:** If you already created this report while setting up Windows or macOS, enable **Linux** as an additional target on that report instead of creating a new one.

## Connect Fleet to Smallstep

1. In the Smallstep console, go to **Settings > Device Management**.
2. Under **Available Providers**, find **Fleet** and select **Connect** (or, if you already connected Fleet for another platform, open that connection and edit it instead).
3. Fill in **API Base URL** (your Fleet server address), **API Token** (from Prerequisites), and **Enrollment Query ID** (the report ID from the previous step). Add a **Name/Alias** if you want one.
4. Select **Connect MDM**.

Within a few minutes, your Fleet hosts appear in Smallstep's **Devices** tab. Smallstep syncs device inventory from Fleet periodically.

## Sync the enrollment report to Smallstep

Confirm Smallstep has each host's identity before you deploy the agent. Without it, the agent can't attest.

1. In Fleet, open the Smallstep enrollment report and confirm it has a row for the host. The report runs on the interval you set, so the first row might not appear right away.
2. In the Smallstep console, go to **Settings > Device Management** and select **Sync** on your Fleet connection.

## Deploy the Smallstep agent with Fleet software

Each package needs a post-install script that writes the agent's configuration and starts the service.

1. Save the following as `smallstep-agent-config.sh`, replacing `<your-team-slug>` and `<your-agents-ca-fingerprint>` with your team slug (**Settings > Team** in Smallstep) and the SHA-256 root fingerprint of your Smallstep Agents authority (**Certificate Manager > Authorities** in Smallstep, under the Agents authority):

   ```bash
   #!/bin/bash
   mkdir -p /etc/step-agent
   cat > /etc/step-agent/agent.yaml <<EOF
   team: "<your-team-slug>"
   fingerprint: "<your-agents-ca-fingerprint>"
   EOF
   systemctl daemon-reload
   systemctl enable step-agent
   systemctl start --no-block step-agent
   ```

   Enter the fingerprint without colons. With colons, the agent can't find the certificate and fails to enroll.

   `--no-block` starts the agent in the background. Without it, the install can fail and roll back, because the agent can't start until Smallstep knows about the device.

2. Download the package for your distribution and architecture: [Debian/Ubuntu x64](https://packages.smallstep.com/stable/linux/step-agent_amd64_latest.deb), [Debian/Ubuntu arm64](https://packages.smallstep.com/stable/linux/step-agent_arm64_latest.deb), [RHEL/Fedora x64](https://packages.smallstep.com/stable/linux/step-agent_x86_64_latest.rpm), or [RHEL/Fedora arm64](https://packages.smallstep.com/stable/linux/step-agent_aarch64_latest.rpm). Earlier versions are available at [releases.smallstep.com](https://releases.smallstep.com).
3. In Fleet, go to **Software**, select **Add software > Custom package**, and upload the package. Attach the post-install script from step 1.
4. Scope the install to the hosts that match that package, using [labels](https://fleetdm.com/guides/managing-labels-in-fleet) for both distribution and architecture. Target `.deb` packages to Debian/Ubuntu hosts and `.rpm` packages to RHEL/Fedora hosts.

If your fleet spans multiple distributions or architectures, repeat steps 2-4 for each variant.

On startup, the agent reads `/etc/step-agent/agent.yaml`, then attests with the host's TPM. Smallstep matches that attestation to the device inventory synced from Fleet.

In the Smallstep console, go to **Devices**. Approve the host if it's pending. Automatic approval depends on your team's enrollment policy.

> **Note:** Fleet can show the package as installed while the agent service is still failing. Check the agent itself, as described in [Verify](https://fleetdm.com/guides/deploy-smallstep-agent-on-linux-with-fleet#verify).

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

On a Fleet-enrolled Linux test host:

1. Confirm the agent service is running:

   ```bash
   sudo systemctl status step-agent
   ```

2. Confirm the agent reports **Connected** and has a device certificate:

   ```bash
   sudo step-agent status
   ```

3. In the Smallstep console, go to **Devices** and confirm the host is listed and approved.
4. In the Smallstep console, go to **Certificate Manager > Inventory** and confirm a freshly issued certificate matching the device.

## Troubleshoot

**Host stays pending in the Smallstep console**

Approve the host in the Smallstep console. Automatic approval depends on your team's enrollment policy. To change the policy, see [Optional: approve devices automatically](https://fleetdm.com/guides/deploy-smallstep-agent-on-linux-with-fleet#optional-approve-devices-automatically).

**Agent service isn't running**

Confirm the software install succeeded on the host's **Software** tab in Fleet, and that the post-install script ran without error. A missing or malformed `/etc/step-agent/agent.yaml` is the most common cause: check the file against step 1 under [Deploy the Smallstep agent with Fleet software](https://fleetdm.com/guides/deploy-smallstep-agent-on-linux-with-fleet#deploy-the-smallstep-agent-with-fleet-software).

**Agent log shows `failed attesting AK ... 404 Not Found`**

Smallstep can't match the agent to a device yet. The host can already appear in **Devices**, as "Awaiting agent registration", and still return this error.

1. Confirm the [osquery extension](https://fleetdm.com/guides/deploy-smallstep-agent-on-linux-with-fleet#deploy-the-osquery-extension) is installed on the host.
2. Verify that the enrollment report has a current row with the host's TPM endorsement key fingerprint (`tpm_ek_fingerprint`).
3. In the Smallstep console, select **Sync** on the Fleet connection.
4. Approve the host if it's pending.

The agent keeps retrying and connects once Smallstep has the device's identity. If it still isn't connected after that, restart it:

```bash
sudo systemctl restart step-agent
```

To find this error, run `journalctl -u step-agent` or check `/var/lib/step-agent/logs/step-agent-system.log`.

**No TPM available**

The agent needs a TPM to attest with Smallstep. Hosts without one can't complete enrollment through this flow.

## Further reading

- [Connect Fleet DM to Smallstep](https://smallstep.com/docs/tutorials/connect-fleet-dm-to-smallstep/): Smallstep's own tutorial, covering macOS and Windows in addition to Linux.
- [Deploy the Smallstep agent on macOS with Fleet](https://fleetdm.com/guides/deploy-smallstep-agent-on-macos-with-fleet)
- [Deploy the Smallstep agent on Windows with Fleet](https://fleetdm.com/guides/deploy-smallstep-agent-on-windows-with-fleet)

<meta name="articleTitle" value="Deploy the Smallstep agent on Linux with Fleet">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="publishedOn" value="YYYY-MM-DD">
<meta name="category" value="guides">
<meta name="description" value="Deploy and register the Smallstep agent on Linux hosts using Fleet's software feature and TPM attestation.">
