# Conditional access: Entra

With Fleet, you can integrate with Microsoft Entra to enforce conditional access on macOS and Windows hosts.

When a host fails a policy in Fleet, Fleet can mark it as non-compliant in Entra. This allows IT and Security teams to block access to third-party apps until the issue is resolved.

Entra conditional access is supported even if you're not using MDM features in Fleet.

If you're migrating from another MDM solution, plan to switch to Fleet for Entra conditional access during the migration. Users might need to sign in again or re-register with Entra. Having an Entra device ID alone doesn't transfer compliance between partners.

Before you switch to Fleet, let your team know that there will be a gap in conditional access coverage. Microsoft only allows one compliance partner to be configured for macOS hosts. [Learn more](https://fleetdm.com/guides/entra-conditional-access-integration#step-2-configure-fleet-in-intune).

## Step 1: Create a "Fleet conditional access" group in Entra

To enforce conditional access, end users must be a member of a group called "Fleet conditional access" in Entra. First create this group in Entra and then assign users to it.

> This group name must exactly match "Fleet conditional access". If the group name does not exactly match (including addition of a prefix or suffix), the connection will fail.

## Step 2: Configure Fleet in Intune

> This step is required even if you only want conditional access on Windows hosts. Fleet connects macOS and Windows to Entra in one setup.

Login to [Intune](https://intune.microsoft.com), and follow [this Microsoft guide](https://learn.microsoft.com/en-us/intune/intune-service/protect/device-compliance-partners#add-a-compliance-partner-to-intune) to add Fleet as compliance partner in Intune.

For **Platform**, select **macOS**.

> If you're migrating from your old MDM solution to Fleet, **macOS** won't appear until you delete your old MDM solution in Intune. When you switch to Fleet there will be a gap in conditional access coverage. Check that Fleet can report compliance for a pilot Mac before relying on the new partner.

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

## Step 4: Deploy Company Portal and an SSO configuration profile

> For Windows, you can skip this step.

Company Portal includes Microsoft's Enterprise SSO extension. Choose one configuration for each Mac.

- **Platform SSO** to register the Mac with Entra and use Entra for Mac login.
- **Enterprise SSO without Platform SSO** for a Mac already registered with Entra if you want to keep the existing Mac login method.

With either profile, fleetd requests a Microsoft-signed ID token through the extension. Fleet verifies the signature and checks the tenant, app, token lifetime, and host nonce. If the token lacks the Entra device ID (`deviceid`), Fleet rejects it.

### Automatically install Company Portal

To configure automatic installation on your macOS hosts, head to **Software > Add software > Fleet-maintained**. Select `Company Portal` and, under **Deploy**, check **Force install**.

!['Company Portal.app' automatic install](../website/assets/images/articles/company-portal-automatic-900x450@2x.png)

You should also configure "Company Portal" as a software package to deploy during "Setup Experience" for hosts that automatically enroll (ADE).
Go to **Controls > Setup experience > Install software > Add software**, select **Company Portal** and select **Save**.

### Add "Company Portal installed" label

Create a dynamic label to target the SSO configuration profile to Macs with Company Portal installed.

Select the avatar on the right side of the top navigation and select **Labels > Add label**.

- Name: `Company Portal installed`
- Description: `Company Portal is installed on the host.`
- Type: `Dynamic`
- Query:
  ```sql
  SELECT 1 FROM apps WHERE bundle_identifier = 'com.microsoft.CompanyPortalMac';
  ```
- Platform: `macOS`

### Deploy the SSO configuration profile

If a profile already handles Microsoft's sign-in URLs, add `com.fleetdm.orbit` to `AppAllowList` in its `ExtensionData` dictionary. Keep any existing entries, separated by commas. If you already use `AppPrefixAllowList`, keep it and add `AppAllowList` alongside it for Orbit. [Apple requires unique URLs across SSO payloads](https://developer.apple.com/documentation/devicemanagement/extensiblesinglesignon), so don't install a second profile for the same URLs.

For a new profile, head to **Controls > OS settings > Configuration profiles > Add profile > Create manually**. Set **Target > Custom > Include all** and select **Company Portal installed**. If you're testing both profiles, use separate labels to keep their targets distinct. If you use another MDM solution, deploy the profile through that MDM.

#### Enterprise SSO without Platform SSO

Upload [entra-enterprise-sso.mobileconfig](https://github.com/fleetdm/fleet/blob/main/docs/solutions/macos/configuration-profiles/entra-enterprise-sso.mobileconfig). This redirect profile lets fleetd use Company Portal's [Enterprise SSO extension](https://learn.microsoft.com/en-us/entra/identity-platform/apple-sso-plugin#device-identity-key-storage) without configuring Platform SSO. It doesn't register a new device with Entra or change the user's Mac login.

The example also allows fleetd to offer Microsoft sign-in when silent sign-in needs user interaction or returns a token without a device ID. If you manage your own profile, set `browser_sso_interaction_enabled` to the integer `1` in the extension's `ExtensionData` and deploy the example's managed preferences payload separately. The payload sets `EnableEntraInteractiveSignIn` to `true` in the `com.fleetdm.orbit` domain. Omit that payload to keep fleetd silent.

#### Platform SSO

To configure [Platform SSO](https://learn.microsoft.com/en-us/intune/intune-service/configuration/platform-sso-macos#step-3---deploy-the-company-portal-app-for-macos), save the following as `company-portal-single-signon-extension.mobileconfig` and upload it.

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

## Step 5: Add Fleet policies

Next, add policies in Fleet that will determine whether a device is marked as "compliant" or "not compliant" in Entra.

Head to **Policies** and select the fleet that you want to enable conditional access for.

1. Click **Manage automations**, turn on **Conditional access**, and click **Save**.
2. For each policy you want to enforce conditional access with, click its **Automation** column, select **Conditional access** from the **Automation** dropdown, and click **Save**.

To enforce conditional access only on Windows hosts, select only Windows policies. To enforce it only on macOS hosts, select only macOS policies.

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

- The Mac has fleetd 1.64.0 or later for silent reporting. To offer sign-in, the Mac also needs a fleetd build that supports `EnableEntraInteractiveSignIn`.
- The SSO profile from [step 4](https://fleetdm.com/guides/entra-conditional-access-integration#step-4-deploy-company-portal-and-an-sso-configuration-profile) allows `com.fleetdm.orbit` in `AppAllowList`.
- The Mac is registered in the same Entra tenant configured in Fleet. A user sign-in alone doesn't establish device identity.
- The end user has signed in to Platform SSO or [initialized Enterprise SSO](https://learn.microsoft.com/en-us/entra/identity-platform/apple-sso-plugin#allow-users-to-sign-in-from-applications-that-dont-use-msal-and-the-safari-browser) in their current Mac session.
- No other host in Fleet has the same Entra device ID. An Entra device ID can belong to only one host. If you re-enrolled the device as a new host, delete the old host in Fleet.

## Disable

If you want to unblock all end users, you can disable conditional access by heading to Entra and turning off the ["Conditional Access" Entra policies](https://fleetdm.com/guides/entra-conditional-access-integration#step-6-add-entra-policies).

## End user experience

### macOS

**Enterprise SSO without Platform SSO** tries to verify the registered Mac silently. If fleetd asks you to sign in, select **Sign in** and use your Microsoft work account. Select **Not now** to dismiss the prompt. Fleet offers sign-in at most once per user on the Mac every 24 hours. Silent retries continue at intervals of up to 10 minutes.

If you dismissed the prompt, you can also sign in to a Microsoft work app in Safari to [initialize the extension](https://learn.microsoft.com/en-us/entra/identity-platform/apple-sso-plugin#allow-users-to-sign-in-from-applications-that-dont-use-msal-and-the-safari-browser). Check that the device ID on the Entra sign-in matches the Mac before testing compliance.

**Platform SSO** prompts users to register with Entra after the profile is deployed.

![Entra ID Platform SSO notification](../website/assets/images/articles/entra-platform-sso-notification-194x59@2x.png)

After following the authentication steps, the user might hit the following message if it attempts to log in to a Microsoft services/apps right away after authenticating via Platform SSO (Fleet can take up to one hour to gather the information and send it to Intune):

![Entra ID Platform SSO refetch needed](../website/assets/images/articles/entra-platform-sso-refetch-needed-431x351@2x.png)

On that scenario, after hitting "Continue" the user will be redirected to [fleetdm.com/turn-on-mdm](https://fleetdm.com/turn-on-mdm), which tells them to select **Fleet icon > My device > Refetch**. The refetch will synchronize data to Intune and the user will be able to log in to Microsoft services/apps without entering credentials.

Fleet also updates Intune on its own once it has verified the host's Entra device ID, which can take up to 10 minutes after the user registers with Platform SSO. If the user still can't log in after refetching, they should wait a few minutes and try again.

### Windows

Users enroll their hosts to Entra via the [Settings > Access work or school workflow](
https://support.microsoft.com/en-us/account-billing/join-your-work-device-to-your-work-or-school-network-ef4d6adb-5095-4e51-829e-5457430f3973).

### Access blocked experience

When a Fleet policy configured for conditional access starts failing on a host, then the user will be logged out and blocked from logging in to Entra ID.

E.g. here's "Microsoft Teams" message on a macOS blocked host:
![Microsoft Teams message user needs to login again](../website/assets/images/articles/entra-conditional-access-microsoft-teams-log-message-1311x111@2x.png)

And here's the error message when trying to re-login:
![User tries to log in again](../website/assets/images/articles/entra-conditional-access-relogin-828x577@2x.png)

Clicking on "Check Compliance" redirects the user to [fleetdm.com/microsoft-compliance-partner/remediate](https://fleetdm.com/microsoft-compliance-partner/remediate).
The user will be able to log in again once the failing policies are remediated.

### Disabling "Conditional Access"

If you wish to disable the "Conditional Access" feature temporarily, we recommend turning off the "Conditional Access" policies on Entra.
On Entra, go to **Protection > Conditional Access > Policies**, then select the policies and turn them off.

### End users turning off MDM in Fleet

If a user turns off MDM by going to **System Settings > Device Management and selecting **Unenroll** on Fleet's enrollment profile then Fleet will report the "MDM turned off" state to Intune and the device will be automatically marked as non-compliant on Entra (even if it's passing all Fleet policies).

## GitOps

To manage conditional access with [GitOps](https://fleetdm.com/docs/configuration/yaml-files), set `conditional_access_enabled` in [`integrations`](https://fleetdm.com/docs/configuration/yaml-files#integrations) for each fleet (use `org_settings` in `default.yml` for "Unassigned") and on each [policy](https://fleetdm.com/docs/configuration/yaml-files#policies) that should block access. Deploy Company Portal as a [custom package](https://fleetdm.com/docs/configuration/yaml-files#packages) and the [SSO profile](https://fleetdm.com/guides/entra-conditional-access-integration#step-4-deploy-company-portal-and-an-sso-configuration-profile) as a [configuration profile](https://fleetdm.com/docs/configuration/yaml-files#apple-settings-and-windows-settings).

<meta name="articleTitle" value="Conditional access: Entra">
<meta name="authorFullName" value="Lucas Manuel Rodriguez">
<meta name="authorGitHubUsername" value="lucasmrod">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-04-27">
<meta name="description" value="Learn how to enforce conditional access with Fleet and Microsoft Entra.">
