# Windows MDM setup

![Windows MDM setup](../website/assets/images/articles/windows-mdm-fleet-1600x900@2x.png)

To set up zero-touch enrollment on Windows, we recommend an OEM service like Dell ReadyImage or Lenovo RTP, described [below](#zero-touch-enrollment-with-an-oem-service).

To control OS settings, updates, and more on Windows hosts, follow the manual enrollment instructions.

If you'd rather enroll hosts through Microsoft Entra ID, follow the instructions to connect Fleet to Microsoft Entra ID. You can further customize that with Windows Autopilot.

To migrate Windows hosts from your current MDM solution to Fleet, follow the [Automatic Windows MDM migration](#automatic-windows-mdm-migration) instructions. To migrate in waves, see [Staged Windows MDM migration](#staged-windows-mdm-migration).

> Fleet supports two ways to enroll Windows hosts: installing Fleet's agent (fleetd), and enrolling through Microsoft Entra ID. End users authenticate through Entra during enrollment, so you can use a third-party identity provider (IdP) if it's federated with Entra. Enrolling against an IdP that isn't federated with Entra isn't currently supported.

## Zero-touch enrollment with an OEM service

You don't need Windows Autopilot, Microsoft Entra ID P1, or Intune to manage Windows hosts with Fleet. We recommend using a service like Dell ReadyImage, Lenovo RTP, or the equivalent from your hardware provider. This works at any scale. It works best for customers with at least 500 PCs, since you can get a better deal from your hardware provider. Fleet is designed to make this easy:

1. [Turn on Windows MDM](#turn-on-windows-mdm) in Fleet.

2. Forward the order email from Fleet to your hardware provider, such as Dell, Lenovo, or HP.

3. The provider installs Fleet's agent (fleetd) on your new PCs before they ship. The enroll secret in the agent's package sets the fleet that new hosts join.

4. When an end user turns on a new PC and it comes online, it enrolls in Fleet. Windows turns MDM on after the end user signs in. See [Manual enrollment](#manual-enrollment) for details.

Fleet's agent (fleetd) enrolls the device into Fleet MDM directly, so you don't connect Fleet to Entra or join hosts to Entra ID. Learn more on the [Windows page](https://fleetdm.com/windows), or see [Autopilot without Autopilot](https://fleetdm.com/articles/autopilot-without-autopilot).

You only need Microsoft Entra ID P1 if you choose Entra automatic enrollment or Autopilot. In that case, each end user needs a P1 license. See [Microsoft licenses you need](#microsoft-licenses-you-need).

For Fleet customers moving from Intune with more than 500 devices who have negotiated a discounted price for these OEM services, Fleet will cover that one-time cost for new PCs during the term of the Fleet Premium subscription.

## Turn on Windows MDM

> Fleet Cloud customers don't need to complete the steps below. Fleet manages the certificate and key for you. Just turn on Windows MDM in **Integrations** > **MDM**.

### Step 1: Generate your certificate and key

Fleet uses a certificate and key pair to authenticate and manage interactions between the Fleet server and a Windows host.

How to generate a certificate and key:

1. With [OpenSSL](https://www.openssl.org/) installed, open your Terminal (macOS) or PowerShell (Windows) and run the following command to create a key: `openssl genrsa --traditional -out fleet-mdm-win-wstep.key 4096`.

2. Create a certificate: `openssl req -x509 -new -nodes -key fleet-mdm-win-wstep.key -sha256 -days 3652 -out fleet-mdm-win-wstep.crt -subj '/CN=Fleet Root CA/C=US/O=Fleet.'`.

> Note: The default `openssl` binary installed on macOS is actually `LibreSSL`, which doesn't support the `--traditional` flag. To successfully generate these files, make sure you're using `OpenSSL` and not `LibreSSL`. You can check what your `openssl` command points to by running `openssl version`.

### Step 2: Configure Fleet with your certificate and key

In your Fleet server configuration, set the contents of the certificate and key in the following environment variables:

> Note: Any environment variable that ends in `_BYTES` expects the file's actual content to be passed in, not a path to the file. If you want to pass in a file path, remove the `_BYTES` suffix from the environment variable.

- [FLEET_MDM_WINDOWS_WSTEP_IDENTITY_CERT_BYTES](https://fleetdm.com/docs/deploying/configuration#mdm-windows-wstep-identity-cert-bytes)
- [FLEET_MDM_WINDOWS_WSTEP_IDENTITY_KEY_BYTES](https://fleetdm.com/docs/deploying/configuration#mdm-windows-wstep-identity-key-bytes)

Restart the Fleet server.

### Step 3: Turn on Windows MDM

1. Navigate to **Settings > Integrations > MDM** page.

2. Next to **Turn on Windows MDM** select **Turn on** to navigate to the **Windows MDM** page.

3. Toggle Windows MDM on. The best practice is to leave **Turn on MDM programmatically** enabled. If you want end users to have to take action to turn MDM on, disable it.

## Manual enrollment

With Windows MDM turned on, enroll a Windows host to Fleet by installing [Fleet's agent (fleetd)](https://fleetdm.com/docs/using-fleet/enroll-hosts).

Windows MDM turns on after an end user signs in to the host. Windows completes MDM enrollment in the context of a signed-in user, so a host with no interactive user session (for example, a freshly imaged, kiosk, or shared device waiting at the lock screen) reports MDM as "Off", and any pending commands, configuration profiles, and disk encryption stay queued. Fleet retries enrollment automatically and finishes within about 30 seconds of the next sign-in.

Windows ties the MDM enrollment to the user who is signed in when MDM turns on. That user is the only one who receives [user-scoped configuration profiles](https://fleetdm.com/guides/custom-os-settings#device-and-user-scope). If you install fleetd while signed in as an IT admin, MDM turns on for the IT admin's account. Deleting that user's account and profile removes the host from MDM, and Fleet still shows MDM as "On" for the host.

> Windows [tamper protection](https://learn.microsoft.com/en-us/defender-endpoint/prevent-changes-to-security-settings-with-tamper-protection) is disabled on a host when MDM is turned on.

### Where Windows stores the MDM certificate

Fleet's MDM identity certificate isn't in `LocalMachine\My`. Windows chooses the certificate store based on the enrollment type. Enrollment through fleetd happens in a user context, so Windows files the certificate in the SYSTEM account's personal store:

`C:\Windows\System32\config\systemprofile\AppData\Roaming\Microsoft\SystemCertificates\My`

A copy also appears in the personal store of the user who was signed in during enrollment. That copy has no private key. Both locations are expected. The private key is stored machine-wide, but the enrollment itself is tied to that user. Removing other users' profiles doesn't affect MDM. Deleting the account and profile of the user who was signed in during enrollment removes the host from MDM. Learn more in [Manual enrollment](#manual-enrollment).

Hosts that enroll through Microsoft Entra ID or Autopilot use a device enrollment instead. Windows files their certificate in `LocalMachine\My`.

### Migrating from another MDM solution

When migrating Windows hosts from another MDM, devices may fail to report MDM as "On." You might see enrollment errors (e.g., 400 or 0x8018000a) in [fleetd logs](https://fleetdm.com/guides/enroll-hosts#debugging). Local accounts can also become locked.

These issues are usually caused by leftover enrollment data or third-party management agents from the previous MDM.

To fix this:

1. Run the [fix-windows-mdm-migration.ps1](https://github.com/fleetdm/fleet/blob/main/docs/solutions/windows/scripts/fix-windows-mdm-migration.ps1) script on affected hosts.

2. Reboot the device.

3. In Fleet, open the host and select **Refetch** on the **Host details** page.

Learn how to [run scripts in Fleet](https://fleetdm.com/guides/scripts#manually-run-scripts).


**Conflicting RMM or management agents:** Third-party RMM agents (such as N-able/SolarWinds, ConnectWise, or Kaseya) installed alongside the previous MDM solution can interfere with Fleet's MDM enrollment and may cause Windows Update to stop functioning. Check for and remove any RMM agents that are no longer needed before or after migrating to Fleet.

**Disconnect button is missing:** If end users can't disconnect from the previous MDM in **Settings > Accounts > Access work or school**, the previous MDM probably blocks manual unenrollment with the [`AllowManualMDMUnenrollment`](https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-experience#allowmanualmdmunenrollment) setting. Remove that setting in the previous MDM before you migrate. In Intune, it's **Manual unenrollment** under **General** in a device restrictions configuration profile.

## Automatic enrollment

_Available in Fleet Premium_

Connecting Fleet to Microsoft Entra ID is optional. The recommended way to automatically enroll Windows workstations is an [OEM service](#zero-touch-enrollment-with-an-oem-service), which doesn't use Entra. Follow the steps in this section only if you want to enroll hosts through Entra ID. Each end user needs a Microsoft Entra ID P1 license.

To automatically enroll Windows workstations through Entra ID when they’re first unboxed and set up by your end users, we will connect Fleet to Microsoft Entra ID.

Connecting Fleet to Entra also enables end users to manually turn on MDM via the [Settings > Access work or school workflow](https://support.microsoft.com/en-us/account-billing/join-your-work-device-to-your-work-or-school-network-ef4d6adb-5095-4e51-829e-5457430f3973#:~:text=If%20you%27ve%20had%20your%20device%20for%20a%20while%20and%20it%27s%20already%20been%20set%20up%2C%20you%20can%20follow%20these%20steps%20to%20join%20your%20device%20to%20the%20network.). Fleet will collect the email and store it as the IdP [username](https://fleetdm.com/guides/foreign-vitals-map-idp-users-to-hosts).

During enrollment, end users are prompted to set up Windows Hello and add a PIN. To see the end user experience, watch [this video](https://www.youtube.com/watch?v=vJ9ciRLfVY8).

After you connect Fleet to Entra, you can customize the Windows setup experience with [Windows Autopilot](https://learn.microsoft.com/en-us/autopilot/windows-autopilot).

### Microsoft licenses you need

Connecting Fleet to Entra has two licensing requirements. One is a subscription for your tenant. The other is a license you assign to each end user. They aren't the same license, and you don't buy the tenant subscription per seat.

| Who | What they need | How many |
| --- | --- | --- |
| Your tenant | A subscription that provides Microsoft Entra ID and automatic MDM enrollment | One for the whole organization. This is a tenant-level subscription, not a per-seat purchase. |
| Each end user who enrolls a host | A Microsoft Entra ID P1 license, assigned to the user | One per end user who automatically enrolls or manually turns on MDM. |
| The admin doing this setup | Nothing | Intune allows unlicensed admin access. |

End users need [Entra ID P1](https://www.microsoft.com/en-us/security/business/microsoft-entra-pricing) only. Don't assign them an Intune license or an EMS E3 license as well. If your end users already have [Microsoft 365 E3 or E5](https://www.microsoft.com/en-us/microsoft-365/enterprise/microsoft365-plans-and-pricing), that includes Entra ID P1, so you're good to go.

Microsoft's [Autopilot licensing requirements](https://learn.microsoft.com/en-us/autopilot/requirements?tabs=licensing) list the subscriptions that qualify:

- Microsoft 365 Business Premium
- Microsoft 365 F1 or F3
- Microsoft 365 Academic A1, A3, or A5
- Microsoft 365 Enterprise E3 or E5
- Enterprise Mobility + Security E3 or E5
- Intune for Education
- Microsoft Entra ID P1 or P2, plus a Microsoft Intune subscription or an alternative MDM service

Any one of these meets Microsoft's requirement, and Fleet is the alternative MDM service in the last option. Step 1a below walks through Enterprise Mobility + Security E3, which is the combination these steps were written against. The Windows Autopilot section later in this guide authors deployment profiles in the Microsoft Intune admin center, so choose a subscription that includes Intune if you plan to use Autopilot.

> **Note:** [Unlicensed admin access](https://learn.microsoft.com/en-us/intune/fundamentals/licensing#unlicensed-admin-access) is on by default for tenants created after July 2021. On an older tenant, your admin account needs an Intune license until someone turns on **Allow access to unlicensed admins** in **Tenant administration > Roles > Administrator Licensing**. That setting can't be undone.

### Step 1: Buy and assign Microsoft licenses

Step 1a is a one-time purchase for your organization. Step 1b is repeated for each end user.

#### Step 1a: Buy one subscription for your tenant

Do this once. You're buying a subscription for the organization, not a seat for each end user. These steps buy Enterprise Mobility + Security E3. Any subscription from the list above works, so substitute the one you want.

1. Sign in to [Microsoft 365 admin center](https://admin.microsoft.com/).

2. In the left-side bar, select **Marketplace**.

3. On the **Marketplace** page, select **All products** and in the search bar below **All products** enter "Enterprise Mobility + Security E3".

4. Find **Enterprise Mobility + Security E3** and select **Details**.

5. On the **Enterprise Mobility + Security E3** page, select **Buy** and follow instructions to purchase the subscription.

> **Note:** Buy a single subscription. Don't buy one per end user, and don't assign it to your own admin account. Skip this step if your tenant already has a qualifying subscription, such as Microsoft 365 E3 or E5.

#### Step 1b: Assign Microsoft Entra ID P1 to each end user

Repeat this for every end user who will enroll a host. For now, do it for one test user so you can complete Step 3.

1. Sign in to [Microsoft Entra admin center](https://entra.microsoft.com).

2. At the top of the page, search "Users" and select **Users**.

3. Select or create a test user and select **Licenses**.

4. Select **+ Assignments** and assign the user a **Microsoft Entra ID P1** license.

> **Note:** Assign Entra ID P1 and nothing else. End users don't need an Intune license or an EMS E3 license to enroll in Fleet. If the user already has Microsoft 365 E3 or E5, they already have Entra ID P1 and you can skip this step.

### Step 2: Connect Fleet to Microsoft Entra ID

The end user will see Microsoft's default initial setup. You can further simplify the initial device setup with Autopilot, which is similar to Apple's Automated Device Enrollment (DEP).

Some Intune/Entra deployments enable automatic enrollment into Intune. Check to ensure **Automatic Enrollment** is not enabled, or your devices will enroll into Intune instead of Fleet and won't appear in Fleet.

In Intune, select **Devices**, and under **Device onboarding**, open the **Enrollment** submenu. Select **Automatic Enrollment**, then select the **Microsoft Intune** application. Set both **MDM user scope** and **Windows Information Protection (WIP) user scope** to **None**.

> **Note:** This sets the scope on Microsoft Intune's own MDM application. In step 10 below, you set **MDM user scope** on the separate **Fleet** application you create, and there it must be **All**. Both applications appear on the same **Mobility (MDM and WIP)** page. Check which one you have open before you change the scope.

> The steps below are grouped so you only switch between Fleet and Entra twice. First you'll copy Fleet's MDM URLs, then do all the Entra configuration, then paste the tenant ID and client ID back into Fleet.

**In Fleet:**

1. Navigate to **Settings** > **Integrations** > **MDM** under **Microsoft Entra**. Next to **Windows enrollment**, select **Connect**.

2. Copy the **MDM URLs** to paste into Entra later.

**In Microsoft Entra:**

3. [Sign in to Microsoft Entra](https://fleetdm.com/sign-in-to/microsoft-automatic-enrollment-tool).

4. On the **Overview** page, find and copy the **Tenant ID**. You'll paste this into Fleet later.

> To set up a new tenant, [follow the Microsoft Entra instructions](https://learn.microsoft.com/en-us/entra/fundamentals/create-new-tenant?tabs=workforce).

> Entra requires a verified domain to set the **Application ID URI** in step 13. If your Fleet URL's parent domain (e.g. acme.com for fleet.acme.com) is already listed as **Verified** in **Domain names**, skip steps 5 and 6.

5. At the top of the page, search "Domain names" and select **Domain names**. Select **+ Add custom domain**, type your Fleet URL (e.g. fleet.acme.com), and select **Add domain**.

6. Use the information presented in Entra to create a new TXT/MX record with your domain registrar, then select **Verify**. If you're a managed-cloud customer, contact Fleet to create a TXT/MX record for you.

7. At the top of the page, search for "Mobility" and select **Mobility (MDM and WIP)**.

8. Select **+ Add application**, then select **+ Create your own application**.

9. Enter "Fleet" as the name of your application and select **Create**.

10. Set MDM user scope to **All**, paste the MDM URLs you copied in step 2, and select **Save**.

11. While on this same page, select the **Custom MDM application settings** link.

12. Click on the **Application ID URI**, which will bring you to the **Expose an API** submenu with an edit button next to the text box.

13. Replace with your Fleet URL (e.g., https://fleet.acme.com) and select **Save**.

14. On the same application, select **Overview** and copy the **Application (client) ID**. You'll paste this into Fleet later.

15. Select **API permissions** from the sidebar, then select **+ Add a permission**.

16. Select **Microsoft Graph**, then select **Delegated permissions**, and select **Group > Group.Read.All** and **Group > Group.ReadWrite.All** and **Add permissions**.

17. Again select **+ Add a permission** and then **Microsoft Graph** and **Application permissions**, select the following:
    + Device > Device.Read.All
    + Device > Device.ReadWrite.All
    + Directory > Directory.Read.All
    + Group > Group.Read.All
    + User > User.Read.All

18. Select **Add permissions**.

19. Select **Grant admin consent for [your tenant name]**, and confirm.

20. Select **Manifest** from the sidebar. Under `optionalClaims`, add `deviceid` to `accessToken`, keep any claims already listed, and select **Save**:

    ```json
    "optionalClaims": {
        "accessToken": [
            {
                "name": "deviceid",
                "essential": false
            }
        ]
    }
    ```

    This adds the host's Entra device ID to the access token Windows sends when it enrolls. Fleet uses it to make sure an enrollment matches the device where the end used logged in. The **Token configuration** page doesn't list `deviceid`, so add it in the manifest. Applications that use v1.0 access tokens already include `deviceid`, and adding it to the manifest doesn't change that. Without it, end users can still enroll, but Fleet can't verify which host an enrollment comes from and logs an error on each enrollment.

**Back in Fleet:**

21. Navigate to **Settings** > **Integrations** > **MDM** under **Microsoft Entra** select **Edit** next to "Microsoft Entra tenant ID added". Under **Entra tenants**, select **Add**, paste the tenant ID you copied in step 4, and select **Add**. If you don't add the Entra Tenant ID, end users will see the "Device management could not be enabled" error, and won't be able to enroll their host.

22. Under **Entra application client IDs**, select **Add**, paste the client ID you copied in step 14, and select **Add**. Microsoft Entra issues v2 access tokens whose audience is the application's client ID, so the client ID is required. If you don't add it, end users will see the "Device management could not be enabled" error, and won't be able to enroll their host.

Now you're ready to automatically enroll Windows hosts to Fleet. The end user will see Microsoft's default initial setup. You can further [simplify the initial device setup with Autopilot](#windows-autopilot), which is similar to Apple's Automated Device Enrollment (DEP).

### Step 3: Test automatic enrollment

Testing automatic enrollment requires a Microsoft Entra ID test user with a Microsoft Entra ID P1 license assigned, and a freshly wiped or new Windows workstation.

If you created and licensed a test user in Step 1b, skip to step 6.

1. Sign in to [Microsoft Entra admin center](https://entra.microsoft.com).

2. At the top of the page, search "Users" and select **Users**.

3. Select **+ New user > Create new user**, fill out the details for your test user, and select **Review + Create > Create**.

4. Go back to **Users** and refresh the page to confirm that your test user was created.

5. Select your test user, select **Licenses > + Assignments**, and assign a **Microsoft Entra ID P1** license.

> **Note:** Enrollment fails silently for an unlicensed user. The MDM URL is empty in `dsregcmd /status` and Fleet logs report an empty `binarySecurityToken`.

6. Open your Windows workstation and follow the setup steps. When you reach the **How would you like to set up?** screen, select **Set up for an organization**. If your workstations have Windows 11, select **Set up for work or school**.

7. Sign in with your test user's credentials and finish the setup steps.

8. When you reach the desktop on your Windows workstation, confirm that your workstation was automatically enrolled to Fleet by selecting the caret (^) in your taskbar and then selecting the Fleet icon. This will navigate you to this workstation's **My device** page.

9. On the **My device** page, below **My device** confirm that your workstation has a **Status** of "Online."

## Windows Autopilot

Windows Autopilot requires Microsoft Entra ID P1. You don't need Autopilot to enroll Windows hosts. For the recommended path, see [Zero-touch enrollment with an OEM service](#zero-touch-enrollment-with-an-oem-service). For the subscriptions that qualify, see [Microsoft licenses you need](#microsoft-licenses-you-need).

### Step 1: Create an Autopilot profile

1. Sign in to [Microsoft Intune](https://intune.microsoft.com/).

2. In the left-side bar, select **Devices > Windows** (under **By platform**). Then select **Enrollment** under **Device onboarding**. Under **Windows Autopilot** select **Deployment Profiles** to navigate to the **Windows Autopilot deployment profiles** page.

3. Select **+ Create profile > Windows PC** and follow steps to create an Autopilot profile. On the **Out-of-box experience (OOBE)** page, set **User account type** to **Standard** if you don't want the first end user to be a local administrator. See [Force a standard user account](#force-a-standard-user-account) below. On the **Assignments** step, select **+ Add all devices**.

### Step 2: Register a test workstation

1. Open your test workstation and follow these [Microsoft instructions](https://learn.microsoft.com/en-us/autopilot/add-devices#desktop-hash-export) to export your workstation's device hash as a CSV. The CSV should look something like `DeviceHash_DESKTOP-2V08FUI.csv`

2. In Intune, in the left-side bar, select **Devices > Windows** (under **By platform**). Then select **Enrollment** under **Device onboarding**. Under **Windows Autopilot** select **Devices** to navigate to the **Windows Autopilot devices** page.

3. Select **Import** and import your CSV.

4. After Intune finishes the import, refresh the **Windows Autopilot devices** page several times to confirm that your workstation is registered with Autopilot.

### Step 3: Upload your organization's logo

1. Navigate to [Microsoft Entra admin center](https://entra.microsoft.com).

2. At the top of the page, search for "Microsoft Entra ID", select **Microsoft Entra ID**, and then select **Company branding** in the sidebar.

3. On the **Company Branding** page, select **Configure** or **Edit** under **Default sign-in experience**.

4. Select the **Sign-in form** tab and upload your logo to the **Square logo (light theme)** and **Square logo (dark theme)** fields.

5. In the bottom bar, select **Review + Save** and then **Save**.

### Step 4: Test Autopilot

1. Wipe your test workstation.

2. After it's been wiped, open your workstation and follow the setup steps. On the screen in which you're asked to sign in, you should see the title "Welcome to [your organization]!" next to the logo you uploaded in Step 3.

### Force a standard user account

By default, Windows makes the first person who signs in to a new device a local administrator. A standard user account limits what someone can install, change, or disable, which reduces the blast radius of a compromised account.

For Autopilot enrollments, Windows sets the first account's privilege level during the out-of-box experience (OOBE), before the device enrolls in any MDM.

Autopilot and MDM enrollment are separate steps. The device contacts the Windows Autopilot deployment service during OOBE and gets its deployment profile, which sets the account type. It then joins Microsoft Entra ID and enrolls in whichever MDM you configured. Autopilot is an Entra ID feature. Intune is only the console for authoring the profile.

#### Force a standard account in your Autopilot profile

1. Sign in to the [Microsoft Intune admin center](https://intune.microsoft.com/) and open the deployment profile you created in Step 1 above.

2. On the **Out-of-box experience (OOBE)** page, set **User account type** to **Standard**. Leave **Deployment mode** set to **User-driven** and **Join to Microsoft Entra ID as** set to **Microsoft Entra joined**.

3. Save the profile.

Microsoft documents every setting on that page in [Configure Autopilot profiles](https://learn.microsoft.com/en-us/autopilot/profiles).

Use user-driven mode. Self-deploying mode and pre-provisioning enroll the device without a user signing in, which Fleet doesn't support.

Edit your existing profile rather than creating a second one. Where a device group is assigned more than one profile, Autopilot applies the oldest profile, which is difficult to troubleshoot.

Standard users can't install software or change protected settings. Use the [Windows setup experience](https://fleetdm.com/guides/windows-linux-setup-experience) to install what end users need at enrollment, and offer other apps as [self-service software](https://fleetdm.com/guides/software-self-service).

> **Note:** Autopilot profile settings apply during OOBE, so changing the profile doesn't demote accounts on devices that are already enrolled. To demote accounts on already enrolled Windows hosts, [run this script](https://github.com/fleetdm/fleet/blob/main/docs/solutions/windows/scripts/demote-admin-to-standard-user.ps1) or reset and re-enroll the host.

### Set a default fleet for new hosts

_Available in Fleet Premium_

By default, Windows hosts enrolled via Autopilot are added to "Unassigned". You can configure a default fleet so that new hosts enrolled into MDM are automatically assigned to a specific fleet, similar to how [Apple Business default fleets](https://fleetdm.com/guides/apple-mdm-setup#set-a-default-fleet-for-hosts-that-automatically-enroll) work.

> **Note:** The default fleet applies only to hosts that enroll through end user-driven enrollment (Microsoft Entra). Hosts that install Fleet's agent before enrolling in MDM keep the fleet from their enroll secret instead.

#### In the UI

1. Head to **Settings > Integrations > MDM > Windows MDM** and select **Edit**.

2. On the **Windows MDM** page, use the **Default fleet** dropdown to select the fleet that new hosts enrolled into MDM should be assigned to.

> **Note:** The **Default fleet** dropdown is disabled until Fleet is connected to Microsoft Entra. Connect Entra first using the steps above.

3. Select **Save**.

#### Via GitOps (YAML)

Add the `windows_automatic_enrollment` key under `mdm` in your `default.yml` file:

```yaml
org_settings:
  mdm:
    windows_automatic_enrollment:
      default_fleet: "💻 Workstations"
```

To clear the default and send new hosts to "Unassigned", set `default_fleet` to an empty string (`""`).

#### How hosts are assigned

A host is assigned to the default fleet only when it enrolls in MDM before Fleet's agent is installed. That's the order Autopilot uses. Fleet applies the default at the moment it links the MDM enrollment to the host record, so:

- Changing the default fleet affects only hosts that enroll after the change. Hosts already in Fleet stay where they are.
- Hosts that already exist in Fleet keep their current fleet when they re-enroll, including hosts you deliberately left in "Unassigned".
- Hosts you moved to another fleet manually aren't moved back to the default.
- Deleting the fleet you set as the default clears the setting, and new hosts go to "Unassigned" until you set a new one.

> **Warning:** Some virtual machines report a placeholder hardware serial such as `System Serial Number` instead of a unique one. Fleet matches a new host to its MDM enrollment by serial number. If two or more unmatched enrollments share a serial, Fleet leaves the host in "Unassigned". This affects Windows MDM enrollment generally, not only default fleets. Configure unique serial numbers on your virtual machines.

## Connect Fleet to Microsoft Graph

_Available in Fleet Premium_

Fleet can read your tenant's Windows Autopilot registry and show every registered device as a **Pending** host before anyone unboxes it. Fleet also records each device's Autopilot group tag and returns it on the hosts API. When a device enrolls, Fleet reuses the pending host instead of creating a second one, and the host keeps the fleet you put it in.

Fleet reads the registry through the Microsoft Graph API, which needs its own Entra app registration. This is not the same as the tenant IDs and client IDs from [automatic enrollment](#step-2-connect-fleet-to-microsoft-entra-id). Those authorize your Windows hosts to enroll into Fleet. This credential is what Fleet authenticates as when it calls Microsoft.

### Step 1: Create an app registration

The application you created for automatic enrollment already holds Microsoft Graph permissions, so it would work here. Create a separate one anyway. That application can read your devices, directory, groups, and users, so a leaked secret from it exposes far more than a list of Autopilot devices.

1. Sign in to [Microsoft Entra](https://entra.microsoft.com/).

2. At the top of the page, search "App registrations" and select **App registrations**.

3. Select **+ New registration**.

4. Enter "Fleet Autopilot sync" as the name, leave the default account type selected, and select **Register**.

5. On the **Overview** page, copy the **Directory (tenant) ID** and the **Application (client) ID**.

### Step 2: Grant the Microsoft Graph permission

1. In the sidebar, select **API permissions**, then select **+ Add a permission**.

2. Select **Microsoft Graph**, then select **Application permissions**.

3. Search "DeviceManagementServiceConfig", select **DeviceManagementServiceConfig.Read.All**, and select **Add permissions**.

4. Select **Grant admin consent for [your tenant name]**, and confirm.

Confirm that **DeviceManagementServiceConfig.Read.All** shows a green check under **Status**. Fleet needs no other permission.

### Step 3: Create a client secret

1. In the sidebar, select **Certificates & secrets**, then select **+ New client secret**.

2. Enter a description, choose when it expires, and select **Add**.

3. Copy the value in the **Value** column.

> **Warning:** Copy the **Value** column, not the **Secret ID** column. Microsoft shows the **Value** once and you can't retrieve it after you leave the page.

Client secrets expire. Microsoft's default is 180 days, and the longest you can choose is 24 months. Fleet learns that a secret expired when a sync fails, so set your own reminder to rotate it.

### Step 4: Add the credential to Fleet

1. In Fleet, navigate to **Settings** > **Integrations** > **MDM**.

2. Under **Microsoft Entra**, find **Microsoft Graph** and select **Connect**.

3. Paste your **Tenant ID**, **Client ID**, and **Client secret**, then select **Save**.

Fleet checks the credential against Microsoft Graph before storing it. If a value is wrong or admin consent is missing, Fleet refuses to save and tells you which of the two it was. Note that a client secret that was just created may take a few seconds before working.

### Verify the connection

Fleet syncs every 5 minutes, so give it a cycle before your devices appear. To check the connection itself, navigate to **Settings** > **Integrations** > **MDM** > **Microsoft Graph**. **Last synced** shows the last sync that succeeded, along with the error from the most recent attempt if it failed.

1. In Fleet, navigate to **Hosts**.

2. Filter by **Status** > **Pending**, or search for the serial number of a device you registered with Autopilot.

> **Note:** When a device enrolls, Fleet matches it to its pending host by the Autopilot device ID that Microsoft assigns, and falls back to the hardware serial number. Devices with a factory placeholder serial, such as `Default string` or `To be filled by O.E.M.`, still show as **Pending** hosts.

New pending hosts land in the fleet set as **Default fleet** in **Settings** > **Integrations** > **MDM** > **Windows MDM**. If you haven't set one, they land in "Unassigned". Enrolling the device doesn't move it, so a fleet you assign now survives enrollment.

## Automatic Windows MDM migration

Fleet can automatically migrate your Windows hosts from another MDM solution to Fleet without end user interaction.

### Step 1: Set up Windows MDM in Fleet

Follow the [steps above](#turn-on-windows-mdm) to turn on Windows MDM in Fleet.

### Step 2: Install Fleet's agent on the hosts

> **Warning:** When a host leaves your current MDM solution, Windows uninstalls every app that solution installed as a line-of-business (MSI) app. If you deployed Fleet's agent (fleetd) this way, the host loses it about 5 minutes later (during Fleet testing), before MDM is turned on. You'll need another remote access tool or help from the end user to reinstall it. Apps installed by the MDM solution's own agent, like Intune Win32 apps, stay installed.
>
> Before you turn on automatic migration:
> - Run the report below on the hosts you plan to migrate.
> - If fleetd is on the list, uninstall it with your current MDM solution (in Intune, change the app's assignment to **Uninstall**). Then reinstall it with a method Windows doesn't remove, such as Group Policy, a script, or an Intune Win32 app.
> - Plan to reinstall the other apps on the list that your end users need, like web browsers, with Fleet.

To find line-of-business apps on your hosts, run this as a live report:

```sql
SELECT p.name, p.version, p.identifying_number
FROM registry r
JOIN programs p ON upper(p.identifying_number) = upper(r.name)
WHERE r.key LIKE 'HKEY_LOCAL_MACHINE\SOFTWARE\Microsoft\EnterpriseDesktopAppManagement\%\MSI'
  AND r.type = 'subkey';
```

1. [Enroll](https://fleetdm.com/docs/using-fleet/enroll-hosts) the Windows hosts you want to migrate to Fleet.

2. Navigate to the **Hosts** tab in the main navigation bar and wait until your hosts are visible in the hosts list.

### Step 3: Enable automatic migration

1. Head back to the **Settings > Integrations > MDM** page.

2. Next to **Windows MDM turned on (servers excluded)** select **Edit** to navigate to the **Windows MDM** page.

3. On the **Windows MDM** page, select **Automatically migrate hosts connected to another MDM solution**. Click **Save** to save the change.

### Step 4: Monitor your hosts as they migrate to Fleet

Once the automatic migration is enabled, Fleet sends a notification to each host to tell it to migrate. This process usually takes a few minutes at most.

You can [track migration progress in Fleet](https://fleetdm.com/guides/mdm-migration#check-migration-progress).

## Staged Windows MDM migration

Automatic migration applies to every eligible Windows host at once. To migrate in waves instead, for example a pilot group first and then one department at a time, run the [windows-migrate-to-fleet-mdm.ps1](https://github.com/fleetdm/fleet/blob/main/docs/solutions/windows/scripts/windows-migrate-to-fleet-mdm.ps1) script on the hosts in each wave.

The script uses the same Windows API as automatic migration. It checks that the host is ready, unenrolls it from the old MDM solution, waits until Fleet shows MDM as off, and then turns on MDM in Fleet. It doesn't reset the device or remove its Microsoft Entra join. If a preflight check fails, it exits without making changes.

The script works whether **Turn on MDM programmatically** is on or off. When it's on, fleetd may turn on MDM in Fleet right after the host leaves the old MDM solution, and the script confirms that instead of enrolling the host itself. When it's off, fleetd doesn't enroll the host, so the script turns on MDM.

### Step 1: Prepare Fleet and your hosts

1. [Turn on Windows MDM](#turn-on-windows-mdm) in Fleet.

2. Make sure **Automatically migrate hosts connected to another MDM solution** is off in **Settings > Integrations > MDM > Windows MDM**. It's a global setting: with it on, Fleet migrates every Windows host on another MDM solution, not only the hosts in your wave.

3. Install fleetd on the hosts with scripts enabled, using a method that survives leaving the old MDM solution. Read the [warning about line-of-business apps](#step-2-install-fleets-agent-on-the-hosts) first.

4. Remove anything that would re-enroll hosts in the old MDM solution. The script stops if it finds the "Enable automatic MDM enrollment using default Azure AD credentials" Group Policy or the Configuration Manager client.

5. In Fleet, go to **Controls > Scripts**, select **Add script**, and upload `windows-migrate-to-fleet-mdm.ps1`. Keep the default script timeout of 300 seconds or longer.

### Step 2: Group hosts into waves

Create a [manual label](https://fleetdm.com/guides/managing-labels-in-fleet) for each wave, such as `Windows MDM migration - pilot` and `Windows MDM migration - wave 1`, and add hosts to it. Start the pilot with a few hosts from each hardware model and site you support.

If your waves already match your fleets, you can skip the labels and migrate one fleet at a time.

### Step 3: Run the script on a wave

1. Go to **Hosts** and filter by the wave's label (or select the wave's fleet).

2. Select the hosts and [batch run](https://fleetdm.com/guides/scripts#batch-execute-scripts) `windows-migrate-to-fleet-mdm.ps1`. To avoid business hours, select **Schedule for later**.

3. Follow the batch in **Controls > Scripts > Batch progress**.

To run the script on every host in a label through the API, use [Batch-run script](https://fleetdm.com/docs/rest-api/rest-api#batch-run-script) with the label's ID in `filters.label_id`.

> A batch scheduled for later runs on the hosts that were in the label when you scheduled it. Hosts you add to the label afterward aren't included, so finish building the wave first.

### Step 4: Check results and move to the next wave

Each host's script output ends with a `RESULT` line and an exit code:

| Exit code | Meaning | What to do |
|-----------|---------|------------|
| `0` | Enrolled in Fleet and checked in. | Nothing. |
| `1`, `2`, `3` | A preflight check failed. No changes were made. | Fix the cause in the output and rerun. |
| `4` | Unenroll failed. The host is still on the old MDM solution. | Check the old MDM solution, then rerun. |
| `5` (before unenroll) | The registry has a leftover enrollment that Fleet counts as MDM On, so Fleet would refuse enrollment. No changes were made. | Investigate the enrollment listed in the output before you delete anything, then rerun. |
| `5` (after unenroll) | An enrollment is still registered after unenroll. The old MDM may already be gone. | Treat the host as possibly unmanaged. Wait a few minutes and rerun. |
| `6`, `7` | The host has no MDM. | Rerun right away. |
| `8` | Enrolled in Fleet, but hasn't checked in yet. | Rerun later to confirm. |

Rerunning is safe: on a host that's already enrolled in Fleet, the script confirms the enrollment and makes no changes.

Before you start the next wave, confirm that each host in the current one shows **MDM status: On** and your Fleet server's URL as the **MDM server URL** on its **Host details** page. You can [track migration progress](https://fleetdm.com/guides/mdm-migration#check-migration-progress) from the dashboard. If hosts report enrollment errors, see [Migrating from another MDM solution](#migrating-from-another-mdm-solution).

## Repurposing or re-enrolling a Windows device via Autopilot

When resetting a device that was previously enrolled in Fleet via Autopilot, follow these steps to avoid enrollment conflicts:

1. In **Fleet > Host details > Actions**, select **Delete** to delete the host record for the device.

2. In **Entra ID > Devices > All devices**, find and delete the stale device object.

3. In **Intune > Devices > Enrollment > Windows Autopilot > Devices**, confirm the hardware hash is still registered, and the correct profile is assigned. Do NOT delete the Autopilot registration.

4. Click **Sync** on the Autopilot devices page and wait for the sync to complete.

5. Reset the device (**Settings > System > Recovery > Reset this PC**, or **wipe/reimage**).

6. Boot into OOBE. The device should display company branding and begin the Autopilot enrollment flow.

If the device skips Autopilot on the first boot, restart it and try again. 
The Autopilot service may need a few minutes to sync after the device record cleanup.

## One-time enroll secrets

By default, when Fleet installs fleetd on a Windows host that turns on MDM, the install command carries your global or fleet-level enroll secret. Anyone who can read that command or the MSI log on the device can use the secret to enroll other devices. To give each device its own single-use enroll secret instead, enable the [`mdm.windows_one_time_enroll_secrets`](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-windows-one-time-enroll-secrets) server setting.

The setting only affects Windows hosts that have MDM turned on. If fleetd was already installed when a host turned on MDM, Fleet doesn't reinstall it, so the host keeps its original enroll secret.

With the setting enabled:

- Fleet delivers each host's secret through the "Fleetd enroll secret" configuration profile. You'll see it in the host's **Host details > OS settings**.
- If a host has to enroll again, for example after its node key was deleted, select **Resend** on the "Fleetd enroll secret" profile. The host enrolls again as the same host at its next MDM check-in.
- If you delete a Windows host in Fleet, it enrolls again on its own. [Learn more](https://fleetdm.com/guides/enroll-hosts#delete-a-host).
- fleetd packages built with a global or fleet-level enroll secret can't enroll a host that has MDM turned on or is registered in Windows Autopilot.

Fleet isn't notified when MDM is turned off on a device, for example when it's re-imaged. To re-enroll these hosts, see [Delete a host](https://fleetdm.com/guides/enroll-hosts#delete-a-host).

If you turn the setting off, hosts that enrolled with a one-time enroll secret can't enroll again until you turn it back on or reinstall fleetd with a package built with a global or fleet-level enroll secret.

## If Fleet refuses a Windows enrollment

Windows identifies a device by its hardware ID when it enrolls. Fleet keeps one enrollment per hardware ID, and a new enrollment can replace it only if it comes from the same host:

- Hosts that enroll by installing Fleet's agent are matched by the host the agent is enrolled as.
- Hosts that enroll through Microsoft Entra are matched by their Entra device ID, which comes from the `deviceid` claim you added in [step 20](#step-2-connect-fleet-to-microsoft-entra-id). If the earlier enrollment came from Fleet's agent and the host is registered in Autopilot, Fleet uses the Entra device ID from its Autopilot registration.

When an enrollment comes from a different host, Fleet refuses it and the device shows an enrollment error. Find the cause below:

- Windows was reinstalled and the device joined Entra again. Rejoining gives the device a new Entra device ID, unless it's registered in Autopilot. Delete the old host in Fleet (**Host details > Actions > Delete**), then enroll the device again. If Fleet wiped the device before the reinstall, it enrolls without this step.
- The device was cloned from an image of a computer that was already enrolled. Clones share the original's hardware ID, and Microsoft doesn't support cloning an enrolled image. Reinstall the clone from an image that was never enrolled. Don't delete the original's host, or the clone takes over its enrollment.
- The `deviceid` claim was removed from the Fleet application in Entra. Add it back as described in [step 20](#step-2-connect-fleet-to-microsoft-entra-id), then enroll the device again.

If the earlier enrollment never appeared as a host, for example because the device was reset before it finished enrolling, there's no host to delete. Fleet removes that enrollment automatically after 30 days without activity, and the device can enroll after that. To change how long Fleet waits, set [`mdm.windows_enrollment_retention`](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-windows-enrollment-retention).

## Troubleshooting

### PIN setup fails with error 0x801C0026

During Windows setup with a Microsoft Entra ID account (automatic enrollment or Autopilot), the **Set up a PIN** step fails with "Something went wrong" and error code `0x801C0026`. Selecting **Try again** succeeds. This mostly happens on virtual machines (VMs) that are restored from a snapshot or created from a cloned image before each run.

`0x801C0026` means Microsoft Entra ID rejected the new Windows Hello key because a key with the same identifier is already registered for the user. When the end user sets a PIN, Windows creates a key pair in the device's TPM and registers the public key with Entra ID. If the VM's virtual TPM state is restored along with the snapshot or image, the TPM starts from the same state each time, so the first key it creates can match a key it registered in an earlier run. On retry, the TPM creates a different key and registration succeeds. Physical devices aren't affected, because their TPM state is never rolled back.

Fleet isn't involved in this step. The PIN prompt appears after enrollment completes, the key is registered directly with Entra ID, and Fleet doesn't send Windows Hello for Business settings.

To work around it:

- Select **Try again**, or select **Skip for now** and set the PIN later in **Settings > Accounts > Sign-in options**.
- Reset the VM's virtual TPM when you restore the VM. For example, in QEMU or UTM, recreate the software TPM state instead of keeping it in the snapshot.

## Turn off Windows MDM

1. Turn off MDM for each host by running [this script](https://github.com/fleetdm/fleet/blob/main/docs/solutions/windows/scripts/uninstall-fleetd-windows.ps1) from Fleet on all your Windows hosts. Note that this script will also remove fleetd from the hosts.

2. Head to **Settings > Integrations > MDM**.

3. In the **Mobile device management (MDM)** section, select **Edit** next to "Windows MDM turned on."

4. Switch **Windows MDM on** to **Windows MDM off** and select **Save**.

<meta name="articleTitle" value="Windows MDM setup">
<meta name="authorFullName" value="Noah Talerman">
<meta name="authorGitHubUsername" value="noahtalerman">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-08-17">
<meta name="articleImageUrl" value="../website/assets/images/articles/windows-mdm-fleet-1600x900@2x.png">
<meta name="description" value="Configuring Windows MDM in Fleet.">
