# Reinstall fleetd on hosts that stop reporting

If an end user deletes fleetd, or it breaks, the host stops reporting to Fleet. Policies, reports, scripts, and software installs all stop working. MDM still works, though, so you can use it to reinstall fleetd. This guide shows how to find these hosts and reinstall fleetd: automatically on macOS, and with MDM commands on macOS and Windows.

> **Note:** Fleet policies (and their automations) can't catch a missing fleetd, because fleetd is what runs them. To find these hosts, compare when fleetd last reported with when the host last checked in over MDM.

## Prerequisites

- MDM turned on, and hosts enrolled in it. Automatic enrollment ([Apple Business](https://fleetdm.com/guides/apple-mdm-setup) or [Windows Autopilot](https://fleetdm.com/guides/windows-mdm-setup)) makes it harder for end users to turn MDM off.
- For the automatic macOS check: an API token for an [API-only user](https://fleetdm.com/guides/fleetctl#create-api-only-user) with the admin or maintainer role.
- For one-off commands: [`fleetctl`](https://fleetdm.com/guides/fleetctl), logged in to your Fleet.

## Reinstall fleetd on macOS automatically

The Fleet API returns two timestamps for each Mac: `seen_time`, the last time fleetd reported, and `last_mdm_checked_in_at`, the last time the Mac checked in over MDM. A Mac with a recent MDM check-in but an old `seen_time` is on and managed, but fleetd isn't running.

The [`reinstall-missing-fleetd-macos.sh`](https://github.com/fleetdm/fleet/blob/main/docs/solutions/api-scripts/reinstall-missing-fleetd-macos.sh) script finds those Macs and sends each one an `InstallEnterpriseApplication` command that reinstalls fleetd. It needs `curl` and `jq`.

1. Download the script and run it with `DRY_RUN=true` to see which hosts it finds:

    ```bash
    FLEET_URL=https://fleet.example.com FLEET_API_TOKEN=your-token DRY_RUN=true ./reinstall-missing-fleetd-macos.sh
    ```

2. Run it again without `DRY_RUN` to send the install command.
3. Schedule it to run daily, for example as a GitHub Actions workflow or a cron job. Keep the API token in your scheduler's secrets.

By default, the script picks Macs whose fleetd hasn't reported in 7 days and that checked in over MDM in the last day. Change these with `STALE_DAYS` and `MDM_RECENT_DAYS`.

> **Note:** If [`mdm.apple_one_time_enroll_secrets`](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-apple-one-time-enroll-secrets) is on, a reinstalled fleetd can't enroll with the secret it already used. Set `RESEND_FLEETD_PROFILE=true`, and the script also resends the "Fleetd configuration" profile to each host, which gives it a new one-time enroll secret.

## Reinstall fleetd on macOS manually

To reinstall fleetd on one Mac, send the same command with `fleetctl`.

1. Save this command as `install-fleetd.xml`:

    ```xml
    <?xml version="1.0" encoding="UTF-8"?>
    <!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
    <plist version="1.0">
    <dict>
      <key>Command</key>
      <dict>
        <key>ManifestURL</key>
        <string>https://download.fleetdm.com/stable/fleetd-base-manifest.plist</string>
        <key>RequestType</key>
        <string>InstallEnterpriseApplication</string>
      </dict>
    </dict>
    </plist>
    ```

2. Send it to the host:

    ```bash
    fleetctl mdm run-command --hosts=HOST_IDENTIFIER --payload=install-fleetd.xml
    ```

3. If one-time enroll secrets are on, go to the host's **Host details > Controls** and select **Resend** next to the "Fleetd configuration" profile.

> There's also a community-built macOS app, [Fleet Agent Installer](https://github.com/spalmesano0/FleetAgentInstaller), that sends this command for you.

## Reinstall fleetd on Windows

The Fleet API doesn't return a Windows host's last MDM check-in, so the automatic check above is macOS only. To reinstall fleetd on a Windows host, send it two MDM commands.

1. Get the current fleetd installer URL and hash from [`meta.json`](https://download.fleetdm.com/stable/meta.json). Use `fleetd_base_msi_url` and `fleetd_base_msi_sha256`. The hash changes with each fleetd release, so don't reuse an old one.
2. Get your fleet's enroll secret. Go to **Hosts**, select the fleet, then select the settings (gear) icon > **Enroll secrets**.
3. Save this command as `add-fleetd.xml`:

    ```xml
    <Add>
      <CmdID>add-fleetd</CmdID>
      <Item>
        <Target>
          <LocURI>./Device/Vendor/MSFT/EnterpriseDesktopAppManagement/MSI/%7BA427C0AA-E2D5-40DF-ACE8-0D726A6BE096%7D/DownloadInstall</LocURI>
        </Target>
      </Item>
    </Add>
    ```

4. Save this command as `install-fleetd.xml`. Replace `MSI_URL`, `MSI_SHA256`, `FLEET_URL`, and `ENROLL_SECRET` with your values:

    ```xml
    <Exec>
      <CmdID>install-fleetd</CmdID>
      <Item>
        <Target>
          <LocURI>./Device/Vendor/MSFT/EnterpriseDesktopAppManagement/MSI/%7BA427C0AA-E2D5-40DF-ACE8-0D726A6BE096%7D/DownloadInstall</LocURI>
        </Target>
        <Data>
          <MsiInstallJob id="{A427C0AA-E2D5-40DF-ACE8-0D726A6BE096}">
            <Product Version="1.0.0.0">
              <Download>
                <ContentURLList>
                  <ContentURL>MSI_URL</ContentURL>
                </ContentURLList>
              </Download>
              <Validation>
                <FileHash>MSI_SHA256</FileHash>
              </Validation>
              <Enforcement>
                <CommandLine>/quiet FLEET_URL="FLEET_URL" FLEET_SECRET="ENROLL_SECRET" ENABLE_SCRIPTS="True"</CommandLine>
                <TimeOut>10</TimeOut>
                <RetryCount>1</RetryCount>
                <RetryInterval>5</RetryInterval>
              </Enforcement>
            </Product>
          </MsiInstallJob>
        </Data>
        <Meta>
          <Type xmlns="syncml:metinf">text/plain</Type>
          <Format xmlns="syncml:metinf">xml</Format>
        </Meta>
      </Item>
    </Exec>
    ```

5. Send both commands, `add-fleetd.xml` first:

    ```bash
    fleetctl mdm run-command --hosts=HOST_IDENTIFIER --payload=add-fleetd.xml
    ```

    ```bash
    fleetctl mdm run-command --hosts=HOST_IDENTIFIER --payload=install-fleetd.xml
    ```

> **Note:** If [`mdm.windows_one_time_enroll_secrets`](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-windows-one-time-enroll-secrets) is on, Fleet refuses a fleet's enroll secret from a Windows host with MDM turned on. Enroll the host in MDM again instead, and Fleet installs fleetd with a new one-time enroll secret.

## Wipe or reset the host

If MDM commands don't bring fleetd back, wipe macOS hosts with **Host details > Actions > Wipe** and reset Windows hosts with **Host details > Actions > Reset**. This erases all data on the host. On Macs that support Erase All Content and Settings, the wipe doesn't reinstall macOS, so it's quick. With automatic enrollment, the host enrolls again and Fleet installs fleetd during setup.

## Verify

1. Go to **Hosts** and search for the host.
2. Check that its status is **Online** and **Last fetched** is recent.

## Prevent tampering

Reinstalling fleetd fixes the problem after it happens. To stop end users from turning off or removing fleetd in the first place:

- **macOS:** Deploy a managed login items profile so end users can't turn off fleetd in **System Settings > General > Login Items**. Learn how in [Prevent tampering of Fleet agent and other login items](https://fleetdm.com/guides/prevent-tampering-login-items).
- **Windows:** Use a policy, a script, and a configuration profile to block removing fleetd and turning off MDM. Learn how in [Prevent tampering of Fleet Orbit on Windows](https://fleetdm.com/guides/prevent-tampering-of-fleet-agent).

To put a profile back automatically when a policy finds it's missing or its settings drifted, use [policy automations to resend configuration profiles](https://fleetdm.com/guides/policy-automation-resend-configuration-profile).

<meta name="articleTitle" value="Reinstall fleetd on hosts that stop reporting">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-12-04">
<meta name="description" value="Find hosts where fleetd stopped reporting and reinstall it over MDM, automatically on macOS and with MDM commands on Windows.">
