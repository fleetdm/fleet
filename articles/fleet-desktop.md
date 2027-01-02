# Fleet Desktop

Fleet Desktop is a self-service portal for your end users. On macOS and Windows, it's an app. On [Linux](https://fleetdm.com/docs/get-started/faq#what-host-operating-systems-does-fleet-support), it shows up in the system tray.

Fleet Desktop unlocks two key benefits:

<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/cI2vDG3PbVo" allowfullscreen></iframe>
</div>

## Deploy Fleet Desktop

Fleet Desktop is deployed automatically when you [enroll hosts](https://fleetdm.com/docs/using-fleet/adding-hosts#fleet-desktop). It shows up in the menu bar on macOS and the system tray on Windows and Linux.

### macOS

The best practice on macOS is to also deploy the [Fleet Desktop app](https://fleetdm.com/software-catalog/fleet-desktop-darwin). The app is required for [patch notifications](https://fleetdm.com/guides/patching-end-user-experience#force-patch-notify-before-patching) and Fleet's [Platform SSO extension](https://fleetdm.com/guides/deploying-apple-account-provisioning-with-fleet). If you want, you can [hide the menu bar icon](#hide-the-menu-bar-icon-on-macos).

1. Add the Fleet Desktop app as a [Fleet-maintained app](https://fleetdm.com/guides/fleet-maintained-apps#add-a-fleet-maintained-app) and under **Deploy**, select **Force install**. Fleet creates a policy that installs the app on Macs that don't have it, and reinstalls it if an end user deletes it.
2. Install it on new Macs during [setup experience](https://fleetdm.com/guides/setup-experience#install-software).

### Windows

The best practice on Windows is to also deploy the [Fleet Desktop app](https://fleetdm.com/software-catalog/fleet-desktop-windows). It opens **My device** in its own window instead of the web browser, and while it's open, its taskbar icon shows how many policies are failing. End users open it from the Start menu. The Fleet Desktop icon stays in the system tray and still opens **My device** in the web browser.

1. Add the Fleet Desktop app as a [Fleet-maintained app](https://fleetdm.com/guides/fleet-maintained-apps#add-a-fleet-maintained-app) and under **Deploy**, select **Force install**. Fleet creates a policy that installs the app on Windows hosts that don't have it, and reinstalls it if it's removed.
2. Install it on new Windows hosts during [setup experience](https://fleetdm.com/guides/windows-linux-setup-experience#install-software).

> On Arm hosts, Windows runs the Fleet Desktop app through its built-in x64 emulation. If a fleet only has Arm hosts, you can add "Fleet Desktop (ARM64)" instead, which runs natively. A fleet can have only one of the two. [Learn more](https://fleetdm.com/guides/fleet-maintained-apps#windows)

> If your Fleet deployment requires [mTLS client certificates](https://fleetdm.com/guides/fleetd-mtls), Fleet hasn't confirmed yet that the Fleet Desktop app on macOS and Windows can load the **My device** page. Fleet is testing this soon ([#55448](https://github.com/fleetdm/fleet/issues/55448)).

## Update Fleet Desktop

Fleet automatically updates the Fleet Desktop menu bar icon on macOS and the system tray item on Windows and Linux. To learn more, visit: [Self-managed agent updates](https://fleetdm.com/docs/deploying/fleetctl-agent-updates#self-managed-agent-updates).

### macOS and Windows

The Fleet Desktop app is a [Fleet-maintained app](https://fleetdm.com/guides/fleet-maintained-apps#update-apps-automatically). To keep it up to date, add a [patch policy](https://fleetdm.com/guides/patching-end-user-experience) for it.

On Windows, if the app is open when Fleet updates it, Fleet closes the app and reopens it after the update.

## Custom transparency link
Organizations with complex security postures can direct end users to a resource of their choice to serve custom content.

> The custom transparency link is only available for users with Fleet Premium

To turn on the custom transparency link in the Fleet UI, click on your profile in the top right and select **Settings**.
On the settings page, go to **Organization Settings > Fleet Desktop > Custom transparency URL**.

For information on setting the custom transparency link via a YAML configuration file, see the [configuration files](https://fleetdm.com/docs/configuration/yaml-files#fleet-desktop) documentation.

## Secure Fleet Desktop

Requests sent by Fleet Desktop and the web page that opens when clicking on the "My Device" tray item use a [Random (Version 4) UUID](https://www.rfc-editor.org/rfc/rfc4122.html#section-4.4) token to uniquely identify each host.

The server uses this token to authenticate requests that give host information. Fleet uses rate limiting and token rotation to secure access to this information.

Successfully brute-forcing this UUID is about [as likely as you getting hit by a meteorite this year](https://pkg.go.dev/github.com/google/uuid#NewRandom).

### Rate limiting

To prevent brute-forcing attempts, Fleet rate-limits the endpoints used by Fleet Desktop on a per-IP basis. If an IP requests more than 1000 **consecutive** invalid UUIDs in a one-minute interval, Fleet will ban requests from such IP for one minute (fail requests with HTTP error code 429). This rate limit algorithm is used to support deployments of Fleet where all hosts are behind the same NAT (all hosts mapped to the same IP).

### Token rotation

```
ℹ️  In Fleet v4.22.0, token rotation for Fleet Desktop was introduced.
```

Starting with Fleet v4.22.0, the server will reject any token older than one hour since it was issued. This helps Fleet protect against unintentionally leaked or brute-forced tokens.

As a consequence, Fleet Desktop will issue a new token if the current token is:

- Rejected by the server
- Older than one hour

This change is imperceptible to users, as clicking on the "My device" tray item always uses a valid token. If a user visits an address with an expired token, they will get a message instructing them to click on the tray item again.

### Single sign-on (SSO)

Fleet can be configured to require an end user to authenticate via SSO to view the "My Device" page. 

> End users can sign in to the [Fleet Desktop app](#deploy-fleet-desktop) on macOS and Windows with a hardware security key, like a YubiKey. To require one with Okta, see [Require a security key for Fleet Desktop with Okta](https://fleetdm.com/guides/require-a-security-key-for-fleet-desktop-with-okta).

First, configure your identity provider (IdP) in **Settings > Integrations > Authentication (SSO) > End users**. It's the same IdP used for [end user authentication](https://fleetdm.com/guides/setup-experience#end-user-authentication) during setup experience.

To require SSO to view the "My Device" page, click on your profile in the top right and select **Settings**.
On the settings page, go to **Organization Settings > Fleet Desktop > End user authentication**.

> If you deploy the [Fleet Desktop app](#deploy-fleet-desktop), end users have to sign in each time the app is relaunched (for example, after an app update, a restart, or quitting the app). On Windows, closing the app's window quits the app. The app doesn't share a session with the Fleet Desktop icon in the menu bar or system tray, or with the end user's web browser, so signing in to one doesn't sign them in to the others.

## Advanced

### Open the Fleet Desktop app from a link

The Fleet Desktop app on macOS and Windows opens `fleet://` links, and starts if it isn't open. Use them in your IT portal, a chat message, or a script to send end users to a page in the app:

| Link | What it does |
|------|--------------|
| `fleet://self-service` | Opens **Self-service** |
| `fleet://software` | Opens **Software** |
| `fleet://policies` | Opens **Policies** |
| `fleet://refetch` | Refetches the host's vitals |
| `fleet://update-all` | Opens **Self-service** and selects **Update all** |
| `fleet://install-all?category_id=<id>` | Opens **Self-service** filtered to a category and selects **Install all**. The end user still confirms the install. |

To find a category's ID, open **My device** from the Fleet Desktop icon in the menu bar or system tray, go to **Self-service**, select the category, and copy the `category_id` value from the web browser's address bar.

### Hide the menu bar icon on macOS

Some Fleet users want to hide the menu bar icon on macOS because of the limited menu bar "real estate." 

If you're enrolling Macs manually, generate a Fleet agent (fleetd) without Fleet Desktop menu bar by excluding the `--fleet-desktop` flag from the `fleetctl package` command.

How to hide the menu bar if you're automatically enrolling Macs via Apple Business:

1. Add this script to Fleet:

```sh
#!/bin/sh

if [ ! -f "/Library/LaunchDaemons/com.fleetdm.orbit.plist" ]; then
    echo "Fleet's agent (fleetd) is not installed."
    exit 1
fi

/usr/bin/plutil -replace EnvironmentVariables.ORBIT_FLEET_DESKTOP -string "false" /Library/LaunchDaemons/com.fleetdm.orbit.plist

# Reload the LaunchDaemon out-of-band. Bootout-ing it directly from this
# script would kill this script too, since orbit is what's running it.
cat << 'EOF' > /private/tmp/fleet-hide-desktop-reload.sh
#!/bin/sh
/bin/sleep 15
/bin/launchctl bootout system /Library/LaunchDaemons/com.fleetdm.orbit.plist
/bin/launchctl bootstrap system /Library/LaunchDaemons/com.fleetdm.orbit.plist
/bin/launchctl bootout system /private/tmp/com.fleetdm.reload.plist
EOF
chmod 744 /private/tmp/fleet-hide-desktop-reload.sh

cat << 'EOF' > /private/tmp/com.fleetdm.reload.plist
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
    <dict>
        <key>Label</key>
        <string>com.fleetdm.reload</string>
        <key>ProgramArguments</key>
        <array>
            <string>/bin/sh</string>
            <string>/private/tmp/fleet-hide-desktop-reload.sh</string>
        </array>
        <key>RunAtLoad</key>
        <true/>
    </dict>
</plist>
EOF

/bin/launchctl bootstrap system /private/tmp/com.fleetdm.reload.plist

echo "Fleet Desktop menu bar icon will be hidden in about 15 seconds."
exit 0
```

This stops the Fleet Desktop process entirely, not just its icon. So, end users lose the menu bar entry point to self-service. If they still need self-service, deploy the [Fleet Desktop app](https://fleetdm.com/software-catalog/fleet-desktop-darwin).

2. Go to a hosts's **Host details** page.
3. Select **Actions > Run script** and run the hide script.

To run this script automatically across all macOS hosts create a policy in Fleet with the following query:

```sql
SELECT 1 FROM plist WHERE
  path = '/Library/LaunchDaemons/com.fleetdm.orbit.plist' AND
  key = 'EnvironmentVariables' AND
  subkey = 'ORBIT_FLEET_DESKTOP' AND
  value = 'false';
```

Then, add connect hide script to this policy via [policy automations](https://fleetdm.com/guides/policy-automation-run-script). 

Fleet's agent (fleetd) upgrades won't re-show the menu bar icon, because upgrades don't touch the plist the script updates.


### Single sign-on (SSO) for Fleet-Desktop-token-authenticated routes

_Available in Fleet Premium_

Fleet Desktop's API routes authenticate with a per-device token, not your Fleet API token. Turning on [`fleet_desktop.sso_enabled`](https://fleetdm.com/docs/configuration/yaml-files#fleet-desktop) adds a second requirement: signing in through your IdP.

See the [Fleet-desktop-token-authenticated routes reference](https://github.com/fleetdm/fleet/blob/main/docs/Contributing/reference/api-for-contributors.md#fleet-desktop-token-authenticated-routes) for how the session requirement, error responses, and exemptions (including during [setup experience](https://fleetdm.com/guides/setup-experience)) work.


### How iOS/iPadOS hosts authenticate

iOS and iPadOS hosts don't run a Fleet Desktop app. Instead, end users reach a self-service page through a [Web Clip configuration profile](https://fleetdm.com/guides/software-self-service#deploy-self-service-on-ios-and-ipados). Fleet authenticates the request via host UUID in the URL.

This UUID-based authentication only works for iOS and iPadOS hosts and is supported for all [device-authenticated API routes](https://github.com/fleetdm/fleet/blob/main/docs/Contributing/reference/api-for-contributors.md#device-authenticated-routes) except the following (neither of which applies to iOS/iPadOS hosts):
- [Reporting an agent error](https://github.com/fleetdm/fleet/blob/main/docs/Contributing/reference/api-for-contributors.md#report-an-agent-error)
- [Download device's MDM manual enrollment profile](https://github.com/fleetdm/fleet/blob/main/docs/Contributing/reference/api-for-contributors.md#download-devices-mdm-manual-enrollment-profile)

Because iOS and iPadOS hosts authenticate by UUID, Fleet also strips identifying details, like hardware serial and configuration profile data, from the [Get host by Fleet Desktop token](https://fleetdm.com/docs/rest-api/rest-api#get-host-by-fleet-desktop-token) response for those hosts.

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="zhumo">
<meta name="authorFullName" value="Mo Zhu">
<meta name="publishedOn" value="2024-04-19">
<meta name="articleTitle" value="Fleet Desktop">
<meta name="description" value="Learn about Fleet Desktop's features for self-remediation and transparency.">
