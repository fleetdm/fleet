# Conditional access: Entra

With Fleet, you can integrate with Microsoft Entra to enforce conditional access on macOS and Windows hosts.

When a host fails a policy in Fleet, Fleet can mark it as non-compliant in Entra. This allows IT and Security teams to block access to third-party apps until the issue is resolved.

Entra conditional access is supported even if you're not using MDM features in Fleet.

Migrating from your current MDM solution to Fleet? The best practice is to switch to Fleet for Entra conditional access at the same time as your MDM migration. Why? While end users are taking action to migrate from your old MDM solution to Fleet, in the same sitting, they can re-register with Platform SSO. 

Before you switch to Fleet, let your team know that there will be a gap in conditional access coverage. Microsoft only allows one compliance partner to be configured for macOS hosts. [Learn more](#step-2-configure-fleet-in-intune).

## Step 1: Create a "Fleet conditional access" group in Entra

To enforce conditional access, end users must be a member of a group called "Fleet conditional access" in Entra. First create this group in Entra and then assign users to it.

## Step 2: Configure Fleet in Intune

> For Windows, you can skip this step.

Login to [Intune](https://intune.microsoft.com), and follow [this Microsoft guide](https://learn.microsoft.com/en-us/intune/intune-service/protect/device-compliance-partners#add-a-compliance-partner-to-intune) to add Fleet as compliance partner in Intune.

For **Platform**, select **macOS**.

> If you're migrating from your old MDM solution to Fleet, **macOS** won't appear until you delete your old MDM solution in Intune. When you switch to Fleet there will be a gap in conditional access coverage. Specific hosts won't have conditional access enforced until the end user re-registers with Platform SSO (sign in to Entra via Company Portal). 

For **Assignments** add the "Fleet conditional access" group you created to **Included groups**. Don't select **Add all users** or pick a different group. Fleet requires the "Fleet conditional access" group.

After this is done, the "Fleet partner" will be shown with a "Pending activation" status.

![Conditional access pending activation](../website/assets/images/articles/compliance-partner-pending-activation-885x413@2x.png)

## Step 3: Connect Fleet to Entra

Now we need to connect and provision Fleet to operate on your Entra ID tenant (activate partner).

To connect Fleet to your Entra account you need your "Microsoft Entra tenant ID", which can be found in https://entra.microsoft.com. You can follow the steps in https://learn.microsoft.com/en-us/entra/fundamentals/how-to-find-tenant to get your tenant ID.

Once you have your tenant ID, in Fleet, head to **Settings > Integrations > Conditional access** and enter the tenant ID.

![Conditional access setup](../website/assets/images/articles/conditional-access-setup-554x250@2x.png)

After clicking **Save** you will be redirected to https://login.microsoftonline.com to consent to the permissions for Fleet's multi-tenant application. 

After consenting you will be redirected back to Fleet (to `/settings/integrations/conditional-access`). If you don't see a green checkmark in Fleet, please verify that you have a "Fleet conditional access" [group in Entra](#step-3-connect-fleet-to-entra). If you do and you still don't see a green checkmark, please [reach out to support](https://fleetdm.com/support).

## Step 4: Deploy Company Portal and the Platform SSO configuration profile

> For Windows, you can skip this step.

The following steps need to be configured for fleets you want to enable Microsoft "Conditional Access".

### Automatically install Company Portal

> For Windows, you can skip this step.

To enroll macOS devices to Entra for Conditional Access you will need to configure Fleet to automatically install the "Company Portal" macOS application.

To configure automatic installation on your macOS hosts, head to **Software > Add software > Fleet-maintained**. Select `Company Portal` and check the **Automatic install** option.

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
The extension must be deployed via configuration profiles. For more information see https://learn.microsoft.com/en-us/intune/intune-service/configuration/platform-sso-macos#step-3---deploy-the-company-portal-app-for-macos.

If you're using Fleet's MDM features, head to **Controls > OS settings > Configuration profiles > + Add profile**.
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

> `UserSecureEnclaveKey` will be mandatory starting in Q3 2025. See [Microsoft's documentation](https://learn.microsoft.com/en-us/entra/identity-platform/apple-sso-plugin#upcoming-changes-to-device-identity-key-storage)

## Step 5: Add Fleet policies

Next, add policies in Fleet that will determine whether a device is marked as "compliant" or "not compliant" in Entra.

Head to **Policies > Automations > Conditional access**.
1. Make sure the feature is enabled for the fleet.
2. Select the policies you want enforce conditional access with.

## Step 6: Add Entra policies

After you add policies in Fleet, you also need to add an Entra "Conditional Access" policy to block end-users access to specific resources when Fleet reports non-compliance. Follow [this Microsoft guide](https://learn.microsoft.com/en-us/entra/identity/conditional-access/concept-conditional-access-policies) to create the policy.

As an example, you can create a policy to "block access to Office 365 on macOS devices reported as non-compliant by Fleet":
![Entra ID Conditional Access policy example](../website/assets/images/articles/entra-conditional-access-policy-554x506@2x.png)

Make sure to assign the "Fleet conditional access" group to the Entra policy.

## Supported Windows hosts

By default, conditional access supports a Windows host only if Fleet can confirm which Entra device the host is. This keeps an end user from making Fleet report their host's compliance for a different device. [Learn more](#stopped-reporting-a-device-id).

Supported by default:

- Hosts that enrolled to Fleet with [automatic enrollment](https://fleetdm.com/guides/windows-mdm-setup#automatic-enrollment) or [Windows Autopilot](https://fleetdm.com/guides/windows-mdm-setup#windows-autopilot).
- Hosts where the end user turned on MDM by signing in with their work account in **Settings > Accounts > Access work or school**.
- Hosts that are joined to Entra or hybrid joined, however they enrolled to Fleet.

Supported only if you set [`microsoft_compliance_partner.windows_trusted_device_id_only`](https://fleetdm.com/docs/configuration/fleet-server-configuration#microsoft-compliance-partner-windows-trusted-device-id-only) to `false`:

- Hosts that enrolled to Fleet by installing fleetd ([manual enrollment](https://fleetdm.com/guides/windows-mdm-setup#manual-enrollment)) and aren't joined to Entra, even if the end user connected their work account in **Access work or school**. This includes hosts set up with a provisioning package or an OEM zero-touch service.

With the option off, an end user on a host that isn't joined to Entra can place a certificate in their own certificate store and make Fleet report their host's status under another device's Entra ID. Hosts that are joined to Entra or hybrid joined are protected either way. To support these hosts without turning the option off, join them to Entra or turn on MDM through Entra. Until you do, Fleet doesn't report them, so Entra policies that require a compliant device block them.

To see which hosts aren't joined to Entra, add this [policy](https://fleetdm.com/securing/what-are-fleet-policies). Hosts that aren't joined fail it. Hosts where the end user turned on MDM in **Access work or school** also fail, but they're supported by default.

```sql
SELECT 1 FROM registry
WHERE key LIKE 'HKEY_LOCAL_MACHINE\SYSTEM\CurrentControlSet\Control\CloudDomainJoin\JoinInfo\%';
```

Some hosts that are supported by default still aren't reported. [Learn why](#supported-host-not-reported).

## Troubleshooting

### Supported host not reported

A host that turned on MDM through Entra isn't reported if:

- **It turned on MDM before Fleet 4.94.0.** Fleet started recording the device ID Microsoft issues when MDM is turned on in 4.94.0.
- **Your Entra app doesn't send the `deviceid` claim.** Fleet reads the device ID from the access token Windows sends when the host turns on MDM. If you connected Fleet to Entra before Fleet 4.94.0 and didn't add `deviceid` to the app's manifest, the token might not include it. When it's missing, the Fleet server logs `Entra access token has no deviceid claim` each time a host turns on MDM. Add the claim by following step 20 in [Connect Fleet to Microsoft Entra ID](https://fleetdm.com/guides/windows-mdm-setup#step-2-connect-fleet-to-microsoft-entra-id).
- **The end user disconnected and reconnected their work account after MDM was turned on.** Entra issued a new device ID that doesn't match the one from when MDM was turned on.

To report the host, turn MDM off and on again.

### Stopped reporting a device ID

Fleet only reports a Windows host's Entra device ID if it can [confirm it](#supported-windows-hosts). If a host no longer has a trusted certificate for a device ID that Fleet already reported, or now reports a different one, Fleet stops reporting that device ID. Fleet then adds a **Fleet stopped reporting Microsoft Entra device ID** activity to the host and logs a warning with the same device ID.

Stopping isn't enough on its own: Entra keeps the last status Fleet reported for that device, which might be compliant.

To make sure the device can't pass conditional access with that status:

1. In Microsoft Entra, go to **Devices > All devices** and search for the device ID from the activity.
2. If the device isn't this host, or it's this host's old device from before it rejoined Entra, select it and select **Disable**.

If the activity says the host now reports a new device ID, the host keeps its access through the new one.

If the activity says the host has no trusted certificate and the device is this host, the host isn't [supported by default](#supported-windows-hosts) or [isn't reported](#supported-host-not-reported).

## Disable

If you want to unblock all end users, you can disable conditional access by heading to Entra and turning off the ["Conditional Access" Entra policies](#step-6-add-entra-policies).

## End user experience

### macOS

After the Platform SSO profile is deployed to end-user devices, users will see a notification and will perform the authentication flow with Entra ID.

![Entra ID Platform SSO notification](../website/assets/images/articles/entra-platform-sso-notification-194x59@2x.png)

After following the authentication steps, the user might hit the following message if it attempts to log in to a Microsoft services/apps right away after authenticating via Platform SSO (Fleet can take up to one hour to gather the information and send it to Intune):

![Entra ID Platform SSO refetch needed](../website/assets/images/articles/entra-platform-sso-refetch-needed-431x351@2x.png)

On that scenario, after hitting "Continue" the user will be redirected to https://fleetdm.com/microsoft-compliance-partner/enroll which will advise to click on the Fleet tray icon "My device" > "🔄 Refetch". The refetch will synchronize data to Intune and the user will be able to log in to Microsoft services/apps without entering credentials.

### Windows

Users enroll their hosts to Entra via the [Settings > Access work or school workflow](
https://support.microsoft.com/en-us/account-billing/join-your-work-device-to-your-work-or-school-network-ef4d6adb-5095-4e51-829e-5457430f3973).

Depending on how the host enrolled to Fleet and turned on MDM, Entra might block it. [Learn which Windows hosts are supported](#supported-windows-hosts).

### Access blocked experience

When a Fleet policy configured for conditional access starts failing on a host, then the user will be logged out and blocked from logging in to Entra ID.

E.g. here's "Microsoft Teams" message on a macOS blocked host:
![Microsoft Teams message user needs to login again](../website/assets/images/articles/entra-conditional-access-microsoft-teams-log-message-1311x111@2x.png)

And here's the error message when trying to re-login:
![User tries to log in again](../website/assets/images/articles/entra-conditional-access-relogin-828x577@2x.png)

Clicking on "Check Compliance" redirects the user to https://fleetdm.com/microsoft-compliance-partner/remediate.
The user will be able to log in again once the failing policies are remediated.

### Disabling "Conditional Access"

If you wish to disable the "Conditional Access" feature temporarily, we recommend turning off the "Conditional Access" policies on Entra.
On Entra, go to **Protection > Conditional Access > Policies**, then select the policies and turn them off.

### End users turning off MDM in Fleet

If a user turns off MDM by going to **System Settings > Device Management and selecting **Unenroll** on Fleet's enrollment profile then Fleet will report the "MDM turned off" state to Intune and the device will be automatically marked as non-compliant on Entra (even if it's passing all Fleet policies).

## GitOps

Here's the full configuration that you can apply via GitOps.
> It is only including the necessary keys for this integration.

`default.yml`:
```yml
labels:
- description: Company Portal is installed on the host.
  label_membership_type: dynamic
  name: Company Portal installed
  platform: darwin
  query: |-
    SELECT 1 FROM apps WHERE bundle_identifier = 'com.microsoft.CompanyPortalMac'
org_settings:
  integrations:
    conditional_access_enabled: true # enables setting for "Unassgined"
```

`fleets/fleet-name.yml` (should be the same for `fleet/unassigned.yml` with the `settings` removed):
```yml
settings:
  integrations:
    conditional_access_enabled: true
controls:
  macos_settings:
    custom_settings:
    - labels_include_all:
      - Company Portal installed
      path: ../lib/fleet-name/profiles/company-portal-single-signon-extension.mobileconfig
policies:
- calendar_events_enabled: false
  conditional_access_enabled: true
  critical: false
  description: Example description for compliance policy 2
  name: Compliance check policy 2
  platform: darwin
  query: SELECT * FROM osquery_info WHERE start_time < 0;
  resolution: Resolution steps for this policy
- calendar_events_enabled: false
  conditional_access_enabled: false
  critical: false
  description: Policy triggers automatic install of Company Portal on each host that's
    missing this software.
  install_software:
    hash_sha256: 931db4af2fe6320a1bfb6776fae75b6f7280a947203a5a622b2cae00e8f6b6e6
      # Company Portal (CompanyPortal-Installer.pkg) version 5.2504.0
  name: '[Install software] Company Portal (pkg)'
  platform: darwin
  query: SELECT 1 FROM apps WHERE bundle_identifier = 'com.microsoft.CompanyPortalMac';
  resolution:
software:
  packages:
  - hash_sha256: 931db4af2fe6320a1bfb6776fae75b6f7280a947203a5a622b2cae00e8f6b6e6
      # Company Portal (CompanyPortal-Installer.pkg) version 5.2504.0
    install_script:
      path: ../lib/fleet-name/scripts/company-portal-darwin-install
    uninstall_script:
      path: ../lib/fleet-name/scripts/company-portal-darwin-uninstall
```

For `lib/fleet-name/profiles/company-portal-single-signon-extension.mobileconfig`: See [Platform SSO configuration profile](#platform-sso-configuration-profile).

<meta name="articleTitle" value="Conditional access: Entra">
<meta name="authorFullName" value="Lucas Manuel Rodriguez">
<meta name="authorGitHubUsername" value="lucasmrod">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-04-27">
<meta name="description" value="Learn how to enforce conditional access with Fleet and Microsoft Entra.">
