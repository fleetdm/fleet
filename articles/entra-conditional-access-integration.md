# Conditional access: Entra

With Fleet, you can integrate with Microsoft Entra to enforce conditional access on macOS and Windows hosts.

When a host fails a policy in Fleet, Fleet can mark it as non-compliant in Entra. This allows IT and Security teams to block access to third-party apps until the issue is resolved.

Entra conditional access is supported even if you're not using MDM features in Fleet.

Migrating from your current MDM solution to Fleet? The best practice is to switch to Fleet for Entra conditional access at the same time as your MDM migration. Why? While end users are taking action to migrate from your old MDM solution to Fleet, in the same sitting, they can re-register with Platform SSO. 

Before you switch to Fleet, let your team know that there will be a gap in conditional access coverage. Microsoft only allows one compliance partner to be configured for macOS hosts. [Learn more](https://fleetdm.com/guides/entra-conditional-access-integration#step-2-configure-fleet-in-intune).

## Step 1: Create a "Fleet conditional access" group in Entra

To enforce conditional access, end users must be a member of a group called "Fleet conditional access" in Entra. First create this group in Entra and then assign users to it.

> This group name must exactly match "Fleet conditional access". If the group name does not exactly match (including addition of a prefix or suffix), the connection will fail.

## Step 2: Configure Fleet in Intune

> This step is required even if you only want conditional access on Windows hosts. Fleet connects macOS and Windows to Entra in one setup.

Login to [Intune](https://intune.microsoft.com), and follow [this Microsoft guide](https://learn.microsoft.com/en-us/intune/intune-service/protect/device-compliance-partners#add-a-compliance-partner-to-intune) to add Fleet as compliance partner in Intune.

For **Platform**, select **macOS**.

> If you're migrating from your old MDM solution to Fleet, **macOS** won't appear until you delete your old MDM solution in Intune. When you switch to Fleet there will be a gap in conditional access coverage. Specific hosts won't have conditional access enforced until the end user re-registers with Platform SSO (sign in to Entra via Company Portal). 

For **Assignments** add the "Fleet conditional access" group you created to **Included groups**. Don't select **Add all users** or pick a different group. Fleet requires the "Fleet conditional access" group.

After this is done, the "Fleet partner" will be shown with a "Pending activation" status.

![Conditional access pending activation](../website/assets/images/articles/compliance-partner-pending-activation-885x413@2x.png)

## Step 3: Connect Fleet to Entra

Now we need to connect and provision Fleet to operate on your Entra ID tenant (activate partner).

> This step must be completed by someone who is both an Entra admin who can grant admin consent (for example, a Global Administrator) and a Fleet admin. Have that person sign in to Fleet and finish the whole step in one browser session. Don't start the flow and then send Microsoft's consent link to someone else. Fleet creates a new consent link each time you select **Save** or open **Settings > Integrations > Conditional access** while setup is incomplete, and only the newest link works. A link you forwarded earlier may be out of date by the time it's used.

To connect Fleet to your Entra account you need your "Microsoft Entra tenant ID". Sign in to [Microsoft Entra](https://entra.microsoft.com), search for **Tenant properties**, and copy the **Tenant ID**.

Once you have your tenant ID, in Fleet, head to **Settings > Integrations > Conditional access** and enter the tenant ID.

![Conditional access setup](../website/assets/images/articles/conditional-access-setup-554x250@2x.png)

After clicking **Save** you will be redirected to [Microsoft's sign-in page](https://login.microsoftonline.com) to consent to the permissions for Fleet's multi-tenant application. 

After consenting you will be redirected back to Fleet (to `/settings/integrations/conditional-access`). If you don't see a green checkmark in Fleet, verify that you have a "Fleet conditional access" [group in Entra](https://fleetdm.com/guides/entra-conditional-access-integration#step-1-create-a-fleet-conditional-access-group-in-entra). If you do and you still don't see a green checkmark, see [Troubleshooting](https://fleetdm.com/guides/entra-conditional-access-integration#troubleshooting).

## Step 4: Deploy Company Portal and the Platform SSO configuration profile

> For Windows, you can skip this step.

The following steps need to be configured for fleets you want to enable Microsoft "Conditional Access".

### Automatically install Company Portal

> For Windows, you can skip this step.

To enroll macOS devices to Entra for Conditional Access you will need to configure Fleet to automatically install the "Company Portal" macOS application.

To configure automatic installation on your macOS hosts, head to **Software > Add software > Fleet-maintained**. Select `Company Portal` and, under **Deploy**, check **Force install**.

!['Company Portal.app' automatic install](../website/assets/images/articles/company-portal-automatic-900x450@2x.png)

You should also configure "Company Portal" as a software package to deploy during "Setup Experience" for hosts that automatically enroll (ADE).
Go to **Controls > Setup experience > Install software > Add software**, select **Company Portal** and select **Save**.

### Add "Company Portal installed" label

> For Windows, you can skip this step.

We will need to create a dynamic label to determine which macOS devices have "Company Portal" installed.

We will use this label to conditionally deploy a Platform SSO configuration profile (next step).

Select the avatar on the right side of the top navigation and select **Labels > Add label**.

- Name: `Company Portal installed`
- Description: `Company Portal is installed on the host.`
- Type: `Dynamic`
- Query:
  ```sql
  SELECT 1 FROM apps WHERE bundle_identifier = 'com.microsoft.CompanyPortalMac';
  ```
- Platform: `macOS`

### Deploy Platform SSO configuration profile

> For Windows, you can skip this step.

For Entra's "Conditional Access" feature we need to deploy a Platform SSO extension for Company Portal.
The extension must be deployed via configuration profiles. For more information, see [Microsoft's Platform SSO docs](https://learn.microsoft.com/en-us/intune/intune-service/configuration/platform-sso-macos#step-3---deploy-the-company-portal-app-for-macos).

If you're using Fleet's MDM features, head to **Controls > OS settings > Configuration profiles > Add profile > Create manually**.
Set **Target > Custom > Include all** and select **Company Portal installed**.

Upload the following configuration profile:
`company-portal-single-signon-extension.mobileconfig`:
```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>PayloadContent</key>
    <array>
        <dict>
            <key>AuthenticationMethod</key>
            <string>UserSecureEnclaveKey</string>
            <key>ExtensionData</key>
            <dict>
                <key>AppAllowList</key>
                <string>com.fleetdm.orbit</string>
            </dict>
            <key>ExtensionIdentifier</key>
            <string>com.microsoft.CompanyPortalMac.ssoextension</string>
            <key>PayloadDisplayName</key>
            <string>Company Portal single sign-On extension</string>
            <key>PayloadIdentifier</key>
            <string>com.apple.extensiblesso.DC6F30E3-2FF3-4AEA-BD5C-9ED17A3ABDD9</string>
            <key>PayloadType</key>
            <string>com.apple.extensiblesso</string>
            <key>PayloadUUID</key>
            <string>DC6F30E3-2FF3-4AEA-BD5C-9ED17A3ABDD9</string>
            <key>PayloadVersion</key>
            <integer>1</integer>
            <key>PlatformSSO</key>
            <dict>
                <key>AuthenticationMethod</key>
                <string>UserSecureEnclaveKey</string>
                <key>TokenToUserMapping</key>
                <dict>
                    <key>AccountName</key>
                    <string>preferred_username</string>
                    <key>FullName</key>
                    <string>name</string>
                </dict>
                <key>UseSharedDeviceKeys</key>
                <true/>
            </dict>
            <key>ScreenLockedBehavior</key>
            <string>DoNotHandle</string>
            <key>TeamIdentifier</key>
            <string>UBF8T346G9</string>
            <key>Type</key>
            <string>Redirect</string>
            <key>URLs</key>
            <array>
                <string>https://login.microsoftonline.com</string>
                <string>https://login.microsoft.com</string>
                <string>https://sts.windows.net</string>
                <string>https://login.partner.microsoftonline.cn</string>
                <string>https://login.chinacloudapi.cn</string>
                <string>https://login.microsoftonline.us</string>
                <string>https://login-us.microsoftonline.com</string>
            </array>
        </dict>
    </array>
    <key>PayloadDisplayName</key>
    <string>Company Portal single sign-on extension</string>
    <key>PayloadIdentifier</key>
    <string>com.fleetdm.platformsso.26CB08D2-8229-4CC2-86B6-1880A165CB4A</string>
    <key>PayloadType</key>
    <string>Configuration</string>
    <key>PayloadUUID</key>
    <string>26CB08D2-8229-4CC2-86B6-1880A165CB4A</string>
    <key>PayloadVersion</key>
    <integer>1</integer>
</dict>
</plist>
```

If you're using another MDM solution, add the same configuration profile and target only macOS hosts with Company Portal installed.

The `AppAllowList` entry lets fleetd ask Entra for a token that proves the host's Entra device ID. Without it, Fleet doesn't report the host's compliance to Intune. If your profile already has an `AppAllowList`, add `com.fleetdm.orbit` to it, separated by a comma.

> `UserSecureEnclaveKey` will be mandatory starting in Q3 2025. See [Microsoft's documentation](https://learn.microsoft.com/en-us/entra/identity-platform/apple-sso-plugin#upcoming-changes-to-device-identity-key-storage)

## Step 5: Add Fleet policies

Next, add policies in Fleet that will determine whether a device is marked as "compliant" or "not compliant" in Entra.

Head to **Policies** and select the fleet that you want to enable conditional access for.

1. Click **Manage automations**, turn on **Conditional access**, and click **Save**.
2. For each policy you want to enforce conditional access with, click its **Automation** column, select **Conditional access** from the **Automation** dropdown, and click **Save**.

To enforce conditional access only on Windows hosts, select only Windows policies. To enforce it only on macOS hosts, select only macOS policies.

> **Note:** Entra can block a new host until Fleet marks it as compliant. For Fleet to do that, turn on conditional access for the host's fleet and make sure the host has at least one Fleet policy. It can be any policy, even one that doesn't use conditional access. Okta is different: it only blocks hosts that fail a policy.

## Step 6: Add Entra policies

After you add policies in Fleet, you also need to add an Entra "Conditional Access" policy to block end-users access to specific resources when Fleet reports non-compliance. Follow [this Microsoft guide](https://learn.microsoft.com/en-us/entra/identity/conditional-access/concept-conditional-access-policies) to create the policy.

As an example, you can create a policy to "block access to Office 365 on macOS devices reported as non-compliant by Fleet":
![Entra ID Conditional Access policy example](../website/assets/images/articles/entra-conditional-access-policy-554x506@2x.png)

Make sure to assign the "Fleet conditional access" group to the Entra policy.

## Troubleshooting

If Fleet can't connect to Entra:

1. Confirm the "Fleet conditional access" group exists in Entra ([step 1](https://fleetdm.com/guides/entra-conditional-access-integration#step-1-create-a-fleet-conditional-access-group-in-entra)) and Fleet is added as a compliance partner in Intune ([step 2](https://fleetdm.com/guides/entra-conditional-access-integration#step-2-configure-fleet-in-intune)).
2. Have an Entra admin who is also a Fleet admin sign in to Fleet, select **Connect**, and approve the permissions in the same session. Don't send Microsoft's consent link to someone else. Fleet creates a new link each time, and only the newest one works.

To see the underlying error, check the Fleet server logs for `setup is not done`, or the `setup_error` field in the `POST /api/latest/fleet/conditional-access/microsoft/confirm` response. If it keeps failing, [reach out to support](https://fleetdm.com/support).

### Fleet doesn't report a Mac's compliance to Intune

Fleet reports a Mac's compliance only after fleetd sends the Mac's Entra device ID. Check that:

- The Mac has fleetd 1.64.0 or later.
- The Platform SSO profile from [step 4](https://fleetdm.com/guides/entra-conditional-access-integration#step-4-deploy-company-portal-and-the-platform-sso-configuration-profile) allows `com.fleetdm.orbit` in `AppAllowList`.
- The end user is signed in to Platform SSO.
- No other host in Fleet has the same Entra device ID. See [Duplicate hosts](https://fleetdm.com/guides/entra-conditional-access-integration#duplicate-hosts).

### Fleet doesn't report a Windows host's compliance to Intune

Fleet reports a Windows host's compliance only after fleetd sends the host's Entra device ID. Check that:

- The host has fleetd 1.66.0 or later.
- The logged-in user has their work account on the host. They either sign in to Windows with it (Entra joined), or they added it in **Settings > Accounts > Access work or school** (Entra registered). fleetd uses that account's Entra sign-in to prove the device ID, so it can't report it while nobody is logged in, or while the logged-in user has no work account on the host. This includes a user who joined the host with **Join this device to Microsoft Entra ID** and still signs in with a local account: joining doesn't add the work account to that local account, so they need to sign in to Windows with their work account.
- Windows has a current Entra sign-in for that account. As the logged-in user, run `dsregcmd /status` in a Command Prompt. On an Entra joined host, `AzureAdJoined` and `AzureAdPrt` are both `YES`. If `AzureAdJoined` is `YES` but `AzureAdPrt` is `NO` and the user signs in with a local account, see the previous item. On an Entra registered host, `WorkplaceJoined` is `YES` and `WorkplaceTenantId` is your Entra tenant ID. If they aren't, sign out of Windows and back in, or remove the work account and add it again.
- No other host in Fleet has the same Entra device ID. See [Duplicate hosts](https://fleetdm.com/guides/entra-conditional-access-integration#duplicate-hosts).
- The host can reach `https://login.microsoftonline.com` directly or through a proxy set in the `HTTPS_PROXY` environment variable. fleetd doesn't use proxy auto-configuration (PAC) files or the WinHTTP proxy setting.
- If several users are logged in at once, the user at the console has their work account on the host. fleetd uses the console user, or the first other active session when nobody is at the console.

### Duplicate hosts

An Entra device ID can belong to only one host in Fleet. If the same device shows up as two hosts, for example after you re-enroll it, replace its motherboard, or rebuild a VM from the same disk, Fleet keeps reporting the host that reported the device ID first. The other host's compliance isn't reported until you delete the old host in Fleet.

## Disable

If you want to unblock all end users, you can disable conditional access by heading to Entra and turning off the ["Conditional Access" Entra policies](https://fleetdm.com/guides/entra-conditional-access-integration#step-6-add-entra-policies).

## End user experience

### macOS

After the Platform SSO profile is deployed to end-user devices, users will see a notification and will perform the authentication flow with Entra ID.

![Entra ID Platform SSO notification](../website/assets/images/articles/entra-platform-sso-notification-194x59@2x.png)

After following the authentication steps, the user might hit the following message if it attempts to log in to a Microsoft services/apps right away after authenticating via Platform SSO:

![Entra ID Platform SSO refetch needed](../website/assets/images/articles/entra-platform-sso-refetch-needed-431x351@2x.png)

On that scenario, after hitting "Continue" the user will be redirected to [fleetdm.com/turn-on-mdm](https://fleetdm.com/turn-on-mdm), which tells them to select **Fleet icon > My device > Refetch**. The refetch will synchronize data to Intune and the user will be able to log in to Microsoft services/apps without entering credentials.

Fleet also updates Intune on its own once it has verified the host's Entra device ID, which can take up to 10 minutes after the user registers with Platform SSO. If the user still can't log in after refetching, they should wait a few minutes and try again.

### Windows

Users enroll their hosts to Entra via the [Settings > Access work or school workflow](
https://support.microsoft.com/en-us/account-billing/join-your-work-device-to-your-work-or-school-network-ef4d6adb-5095-4e51-829e-5457430f3973). They select **Connect** and sign in with their work account.

Fleet reports a Windows host's compliance to Intune while a user with their work account on the host is logged in. That's a user who signs in to Windows with their work account, or a user who signs in with a local account and added their work account in **Settings > Accounts > Access work or school**. Fleet reports the host the next time it runs policies on the host, which can take up to two hours. To report it right away, the user can select the Fleet tray icon > **My device** > **Refetch**.

If a user selects **Join this device to Microsoft Entra ID** instead, Windows joins the host to Entra but doesn't add the work account to the Windows account they're signed in with. Fleet reports the host only after they sign in to Windows with their work account.

### Access blocked experience

When a Fleet policy configured for conditional access starts failing on a host, then the user will be logged out and blocked from logging in to Entra ID.

E.g. here's "Microsoft Teams" message on a macOS blocked host:
![Microsoft Teams message user needs to login again](../website/assets/images/articles/entra-conditional-access-microsoft-teams-log-message-1311x111@2x.png)

And here's the error message when trying to re-login:
![User tries to log in again](../website/assets/images/articles/entra-conditional-access-relogin-828x577@2x.png)

Clicking on "Check Compliance" redirects the user to [fleetdm.com/microsoft-compliance-partner/remediate](https://fleetdm.com/microsoft-compliance-partner/remediate).
The user will be able to log in again once the failing policies are remediated. Fleet updates Intune when it checks policies on the host, about once an hour. To update it right away, the user selects **Fleet icon > My device > Refetch**.

### Disabling "Conditional Access"

If you wish to disable the "Conditional Access" feature temporarily, we recommend turning off the "Conditional Access" policies on Entra.
On Entra, go to **Protection > Conditional Access > Policies**, then select the policies and turn them off.

### End users turning off MDM in Fleet

If a user turns off MDM by going to **System Settings > Device Management and selecting **Unenroll** on Fleet's enrollment profile then Fleet will report the "MDM turned off" state to Intune and the device will be automatically marked as non-compliant on Entra (even if it's passing all Fleet policies).

## GitOps

To manage conditional access with [GitOps](https://fleetdm.com/docs/configuration/yaml-files), set `conditional_access_enabled` in [`integrations`](https://fleetdm.com/docs/configuration/yaml-files#integrations) for each fleet (use `org_settings` in `default.yml` for "Unassigned") and on each [policy](https://fleetdm.com/docs/configuration/yaml-files#policies) that should block access. Deploy Company Portal as a [custom package](https://fleetdm.com/docs/configuration/yaml-files#packages) and the [Platform SSO profile](https://fleetdm.com/guides/entra-conditional-access-integration#step-4-deploy-company-portal-and-the-platform-sso-configuration-profile) as a [configuration profile](https://fleetdm.com/docs/configuration/yaml-files#apple-settings-and-windows-settings).

<meta name="articleTitle" value="Conditional access: Entra">
<meta name="authorFullName" value="Lucas Manuel Rodriguez">
<meta name="authorGitHubUsername" value="lucasmrod">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-04-27">
<meta name="description" value="Learn how to enforce conditional access with Fleet and Microsoft Entra.">
