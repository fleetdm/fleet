# Apple MDM setup

To turn on macOS, iOS, and iPadOS MDM features, follow the instructions on this page to connect Fleet to Apple Push Notification service (APNs).

To use automatic enrollment (aka zero-touch) features on macOS, iOS, and iPadOS, follow instructions to connect Fleet with Apple Business (AB).

To turn on MDM features on other platforms, head to the [Windows MDM setup](https://fleetdm.com/guides/windows-mdm-setup) or [Android MDM setup](https://fleetdm.com/guides/android-mdm-setup) guides. Migrating from another MDM solution? See the [macOS](https://fleetdm.com/guides/mdm-migration), [Windows](https://fleetdm.com/guides/windows-mdm-setup#automatic-windows-mdm-migration), and [Android BYOD](https://fleetdm.com/guides/android-byod-mdm-migration) migration guides.

## Turn on Apple MDM

Apple uses Apple Push Notification service (APNs) APNs to authenticate and manage interactions between Fleet and hosts.

> Apple requires that APNs certificates are renewed annually.
> - If your certificate expires, you must turn MDM off and back on for all Apple hosts. If this happens, configuration profile changes and other MDM commands will remain stuck in “Pending” until renewal.
> - When renewing, be sure to use the same Apple ID from year-to-year. If you don't, you will have to turn MDM off and back on for all Apple hosts. The recommended approach is to use a shared Apple Developer account to generate the APNs certificate to make sure it can be renewed regardless of an employee's availability.

How to connect Fleet to APNs:

1. In Fleet, navigate to the **Settings > Integrations > MDM** page.

2. Select **Turn on** for Apple (macOS, iOS, iPadOS) MDM.

3. Select **Download CSR** to download a certificate signing request (CSR) for Apple Push Notification service (APNs).

4. Sign in to [Apple Push Certificates Portal](https://identity.apple.com/pushcert/). If you don't have an Apple Account, create one.

5. In Apple Push Certificates Portal, select **Create a Certificate**, upload your CSR, and download your APNs certificate.

6. Upload APNs certificate (.pem file) in Fleet.

### Renew APNs

1. In Fleet, navigate to the **Settings > Integrations > MDM** page.

2. Select **Edit** next to **Apple MDM turned on**.

3. Select **Renew certificate** and then select **Download CSR** to download a certificate signing request (CSR) for Apple Push Notification service (APNs).

4. Sign in to [Apple Push Certificates Portal](https://identity.apple.com/pushcert/).

5. In Apple Push Certificates Portal, select **Renew** next to your certificate. Make sure that the certificate's **Common Name (CN)** matches the one presented in Fleet. If you choose a different certificate, you must turn MDM off and back on for all Apple hosts.

6. Upload your CSR and download a new APNs certificate.

7. Upload the APNs certificate (.pem file) in Fleet.

## Apple Business (AB)

> Available in Fleet Premium

Connect Fleet to your AB to allow automatic enrollment for company-owned and [Account-driven User Enrollment](https://fleetdm.com/guides/enroll-personal-byod-ios-ipad-hosts-with-managed-apple-account) for personal (BYOD) macOS, iOS, and iPadOS hosts.

### Re-enrolling AB hosts

When an AB host re-enrolls in Fleet (e.g., after a wipe or OS reinstall), Fleet automatically:
  - Cancels pending MDM commands, script runs, and software installs
  - Clears completed commands, scripts, and software from the previous enrollment
  - Resets host labels

This means you **do not need to delete** an AB host from Fleet before re-enrolling it. Fleet handles clearing stale state automatically.

> This automatic state clearing does not apply to hosts undergoing AB MDM migration. During migration, the host's existing state (labels, pending activity) is preserved to ensure a seamless transition from your previous MDM solution.

### To connect Fleet to AB, you have to add an AB token to Fleet. To add an AB token:

How to connect Fleet to AB:

1. In Fleet, navigate to the **Settings > Integrations > MDM** page.

2. Under **Apple Business (AB)**, select **Add AB**.

3. Select **Download public key** to download a public key for AB.

4. Sign in to [Apple Business](https://business.apple.com). If your organization doesn't have an account, create one.

5. Select **Devices > Management Services**, then select **Add** next to **Device Management Services** (or **Set Up** if this is your first device management service).

6. Select **Connect external device management** and select **Continue**.

7. Enter a name for the server such as "Fleet" and upload the public key downloaded in step 3 and select **Next**.

8. Download the service token and select **Done**.

9. In the **Default Device Assignment** section, assign the newly created server as the default for your Macs, iPhones, and iPads. Then select **Save**.
10. In Fleet, upload the service token (.p7m file) downloaded in step 8.

macOS, iOS, and iPadOS hosts listed in AB and assigned to a Fleet will sync to Fleet and appear in the Hosts view with the **MDM status** label set to "Pending".

When one of your uploaded AB tokens has expired or is within 30 days of expiring, you will see a warning banner at the top of page reminding you to renew your token.

### Restrict Apple Account sign-in (Managed Apple Accounts)

Apple Business has settings that restrict which Apple Accounts can sign in on your organization's devices. Read more about [Apple user access](https://support.apple.com/guide/business/customize-user-access-to-apps-and-services-axm53xk34bq/web).

Of the restrictions Apple lists, only the ones that mention the MDM `Get Token` message involve Fleet. All the others are enforced entirely by Apple Business and work without any Fleet involvement.

When **Allow Managed Apple Account on** is set to **Managed devices only** or **Supervised devices only**, the device asks Fleet to confirm it's managed during Managed Apple Account sign-in. Apple checks Fleet's response before allowing the sign-in.

Hosts that automatically enroll (ADE) are tied to an AB, and Fleet uses that AB for sign-in. Manually enrolled hosts aren't tied to an AB, so Fleet uses your default AB for sign-in. If you've added one AB, it's the default. If you've added more than one, set the default in **Settings > Integrations > MDM > Apple Business (AB)**: select **Actions** next to an AB and select **Set as default for sign-in**.

On manually enrolled hosts, Apple blocks Managed Apple Account sign-in if:

- You've added more than one AB and none is set as the default.
- The Managed Apple Account belongs to a different AB than the default.

> - Only turn on these restrictions if you're just starting to roll out Managed Apple Account sign-in. If your end users already sign in with Managed Apple Accounts, leave them off for now. Hosts enrolled before Fleet 4.93 can't sign in to Managed Apple Accounts while these restrictions are on, until their next enrollment profile renewal (approximately every 6 months). Hosts that enroll on Fleet 4.93 or later support them right away.
> - If end users on these hosts try to sign in, they see a **Verification Failed** dialog: "You can't sign into this device using this Apple ID. Contact your organization's administrator for assistance." On hosts enrolled with a Managed Apple Account (ADUE), they see **Sign-in Failed** with `AKAuthenticationError error -7013`.
> - If you want to turn it on sooner, [renew the hosts' MDM certificates](#renew-mdm-certificates).
> - Virtual machines (VMs) don't support Managed Apple Accounts and never have. After going through the SSO flow, the VM shows a sign-in verification failure (verified on macOS 26 and macOS 15).

### Renew AB:

> Token status is indicated in the **Renew date** column: tokens less than 30 days from expiring will have a yellow indicator, and expired tokens will have a red indicator.

1. Sign in to [Apple Business](https://business.apple.com/).

2. Select **Devices > Management** and select your MDM server.

3. Select the three dots and select **Download Token**.

4. In Fleet, navigate to the **Settings > Integrations > MDM** page.

5. Under **Apple Business (AB)** select **Edit** next to **Company-owned (ADE) and personal (BYOD) enrollment...**, and then find the token that you want to renew.

6. Select the **Actions > Renew** for the token.

7. Upload the token (.p7m file) downloaded in step 3.

### Set a default fleet for hosts that automatically enroll

Hosts that automatically enroll are assigned to a default fleet. To configure the default fleet for macOS, iOS, and iPadOS hosts:

1. Create a fleet, if you have not already, following [this guide](https://fleetdm.com/guides/fleets).

2. Navigate to the **Settings > Integrations > MDM** page and select **Edit** under **Apple Business (AB)**.

3. Select the **Actions** dropdown for the AB token you want to update, and then select **Edit fleets**.

4. Select the default fleet for each platform, and select **Save** to save your selections.

> If no default fleet is set for a host platform (macOS, iOS, or iPadOS), then newly enrolled hosts of that platform will be placed in "Unassigned".

 > A host can be transferred to a new (not default) fleet before it enrolls. In the Fleet UI, go to **Hosts**, select the host's checkbox, and select **Transfer**.

### Default automatic enrollment profile

When macOS, iOS, or iPadOS hosts automatically enroll through Apple Business, Fleet sends an automatic enrollment (ADE) profile to Apple that controls how the Setup Assistant behaves. If no custom profile is uploaded for a fleet, Fleet uses a built-in default profile.

The default profile sets options such as whether enrollment is mandatory, which Setup Assistant panes are skipped, and whether the MDM profile is removable. See the [Setup Assistant pane options](https://fleetdm.com/learn-more-about/apple-setup-assistant).

#### Where to view the default profile

- **Fleet UI:** Navigate to **Controls > Setup experience > Setup Assistant**. When no custom profile is uploaded, you can select **Download** to download the default profile JSON that your Fleet instance is currently using.
- **API:** `GET /api/v1/fleet/enrollment_profiles/automatic/default`

#### Stored once, never auto-refreshed

The default profile is stored once per Fleet instance — at the time of your first automatic enrollment registration with Apple — and is **not** refreshed by Fleet upgrades, by adding or removing AB tokens, or by any other normal operation. This means that even if a newer version of Fleet ships updated default values, existing Fleet instances will continue using the default profile that was originally stored.

#### Updating to Fleet's latest defaults

There is no in-product "reset to latest default" action today. If you want your Fleet instance to use newer default values introduced in a later Fleet release:

1. Check the latest defaults by reviewing the [REST API documentation](https://fleetdm.com/docs/rest-api/rest-api#get-fleet-default-mdm-setup-enrollment-profile) or by checking a freshly created Fleet instance.

2. Create a custom enrollment profile JSON containing the desired values. See the [Setup Assistant section of the setup experience guide](https://fleetdm.com/guides/setup-experience#setup-assistant) for instructions on creating and uploading a custom profile.

3. Upload it via the Fleet UI (**Controls > Setup experience > Setup Assistant > Add profile**) or the [API](https://fleetdm.com/docs/rest-api/rest-api#update-custom-mdm-setup-enrollment-profile).

## Turn on MDM on a host

Fleet supports manually turning on MDM for macOS hosts that are already enrolled in Fleet.

End users can turn on MDM from their **Fleet Desktop > My device** page.

You can trigger policy automations right when MDM is turned on, because Fleet re-evaluates all policies immediately after MDM is turned on. In your policy's query, use `server_url` in the [`mdm` table](https://fleetdm.com/tables/mdm) to detect that a host is talking to Fleet for MDM features.

> If **Allow only Apple Business enrollments** is on, manual enrollment is blocked. End users see a banner explaining that only devices listed in Apple Business can enroll. To allow manual enrollment, turn the setting off in **Organization settings > Advanced options**.

### Host is in Apple Business (AB)

#### If a macOS host is listed in AB:

1. The end user will see a **Turn on MDM** banner at the top of their **My device** page.

2. Clicking **Turn on MDM** opens a modal with a step-by-step instruction on how to turn on MDM on their host.

3. After completing the steps, the host has MDM features turned on.

### Host isn't in AB

#### If the host isn’t in AB, users can still turn on MDM:

1. On the **My device** page, the end user sees the same **Turn on MDM** banner.

2. Clicking **Turn on MDM** opens a new tab.
   - If [IdP authentication](https://fleetdm.com/guides/setup-experience#require-idp-authentication) is enabled, the end user is prompted to sign in with your organization’s identity provider (IdP).
   - If authentication is successful, or if IdP authentication is disabled, the end user is taken to a page with instructions to download an enrollment profile and install it on their macOS host.

## Volume Purchasing Program (VPP)

> Available in Fleet Premium

Connect Fleet to VPP to deploy [Apple App Store apps](https://fleetdm.com/guides/install-app-store-apps) to your hosts.

1. In Fleet, select your avatar on the far right of the main navigation menu, and then **Settings > Integrations > MDM**.

2. Under **Apple Business (AB)**, select **Add VPP** next to **Volume Purchasing Program (VPP)**.

3. Sign in to [Apple Business](https://business.apple.com). If your organization doesn't have an account, select **Sign up now**.

4. Head to **Settings > Organizational Units** and select the organizational unit you want to use. Each token is based on an organizational unit in Apple Business. Select **Download** next to **Content Token**. Each token is based on an organizational unit in Apple Business.

5. Upload the content token (.vpptoken file) to Fleet.

6. Under **Fleets**, choose **All fleets**, or choose **Custom** and select which fleet(s) this VPP token should be assigned to.

To edit the token's fleet assignments later, head back to **Settings > Integrations > MDM** and select **Edit** next to **Volume Purchasing Program (VPP)**. Select the token's **Actions** dropdown, and then select **Edit fleets**.

### Renew VPP:

> Token status is indicated in the **Renew date** column: tokens less than 30 days from expiring will have a yellow indicator, and expired tokens will have a red indicator.

1. Navigate to the **Settings > Integrations > MDM** page

2. Under **Apple Business (AB)**, select **Edit** next to **Volume Purchasing Program (VPP)** and then find the token that you want to renew.

3. Select **Actions > Renew** for the token.

4. Sign in to [Apple Business](https://business.apple.com).

5. Head to **Settings > Organizational Units** and select the token's organizational unit for the token you're renewing, and then select **Download** next to **Content Token**.

6. Upload the content token (.vpptoken file) to Fleet.

## Best practice

Most organizations only need one AB token and one VPP token to manage their macOS, iOS, and iPadOS hosts.

These organizations may need multiple AB and VPP tokens:

- [Managed Service Providers (MSPs)](#msps)
- [Enterprises that acquire](#enterprises-that-acquire) new businesses and as a result inherit new hosts
- [Umbrella organizations](#umbrella-organizations) that preside over entities with separated purchasing authority (i.e. a hospital or university)
- [International organizations](#international-organizations) that manage hosts across multiple countries

Multiple VPP tokens can be assigned to a single fleet. When adding an app to a fleet, select the VPP token it should be available from.

### MSPs

For MSPs, the best practice is to have one AB and VPP connection per client.

The default fleets for each client's AB token will look like this:
- macOS: 💻 Client A - Workstations
- iOS: 📱🏢 Client A - Company-owned iPhones
- iPadOS:🔳🏢 Client A - Company-owned iPads

Client A's VPP token will be assigned to the above fleets.

### Enterprises that acquire

For enterprises that acquire, the best practice is to add a new AB and VPP connection for each acquisition.

These will be the default fleets:

Enterprise AB token:
- macOS: 💻 Enterprise - Workstations
- iOS: 📱🏢 Enterprise - Company-owned iPhones
- iPadOS:🔳🏢 Enterprise - Company-owned iPads

The enterprises's VPP token will be assigned to the above fleets.

Acquisition AB token:
- macOS: 💻 Acquisition - Workstations
- iOS: 📱🏢 Acquisition - Company-owned iPhones
- iPadOS:🔳🏢 Acquisition - Company-owned iPads

The acquisitions's VPP token will be assigned to the above fleets.

### Umbrella organizations

For umbrella organizations (e.g., a hospital system or university) where each entity has its own purchasing authority, the best practice is to have one AB and VPP connection per entity.

The default fleets for each entity's AB token will look like this:
- macOS: 💻 Entity A - Workstations
- iOS: 📱🏢 Entity A - Company-owned iPhones
- iPadOS: 🔳🏢 Entity A - Company-owned iPads

Entity A's VPP token will be assigned to the above fleets.

### International organizations

For international organizations that manage hosts across multiple countries, the best practice is to have one AB and VPP connection per country. Apple Business and VPP tokens are tied to a specific country or region.

How you organize fleets depends on whether each country needs a different baseline configuration.

#### Same baseline in every country

Keep hosts in the same fleets. Set the same default fleets for each country's AB token:
- macOS: 💻 Workstations
- iOS: 📱🏢 Company-owned iPhones
- iPadOS: 🔳🏢 Company-owned iPads

Assign each country's VPP token to the above fleets. When you add an App Store app, choose the VPP token that has the app's licenses.

Personal (BYOD) hosts enrolled with Account-driven User Enrollment (ADUE) can only get app licenses from VPP tokens in the Apple Business that owns the host's Managed Apple Account. For example, a host with a Managed Apple Account from your US Apple Business can't install an app that uses your Japan VPP token. If you manage personal hosts in several countries, keep each country's personal hosts in their own fleet.

#### Different baseline per country

Create separate fleets for each country. The default fleets for each country's AB token will look like this:
- macOS: 💻 Country A - Workstations
- iOS: 📱🏢 Country A - Company-owned iPhones
- iPadOS: 🔳🏢 Country A - Company-owned iPads

Each country's VPP token will be assigned to the above fleets.

## Simple Certificate Enrollment Protocol (SCEP)

Fleet uses SCEP certificates (1 year expiry) to authenticate the requests hosts make to Fleet. Fleet
renews each host's SCEP certificates automatically every 180 days.

For manually enrolled devices, if SCEP certificate renewal fails, MDM will be turned off on the host. The user will need to re-enroll the device to restore MDM management.

### Renew MDM certificates

To renew hosts' certificates before the automatic renewal, for example to move hosts from SCEP to ACME or to use a new Apple MDM feature:

- **One host:** Go to the host's **Host details** page and select **Actions > Renew MDM certificate**.
- **Many hosts:** Use `fleetctl` or the [Renew hosts' MDM certificates](https://fleetdm.com/docs/api/rest-api#renew-hosts-mdm-certificates) API endpoint.

```sh
fleetctl mdm renew-certificate --hosts=C02XL0GSJG5J,C02ZP1ABMD6R
```

```sh
fleetctl mdm renew-certificate --fleet=2 --label="Engineering Macs"
```

To check whether hosts renewed, see each host's `last_mdm_enrolled_at` in the [List hosts](https://fleetdm.com/docs/api/rest-api#list-hosts) API endpoint, or the **Host details** page.

> - Fleet renews about 100 hosts per hour. For example, 5,000 hosts take a little over 2 days.
> - Offline hosts renew the next time they come online.
> - For manually enrolled hosts, if renewal fails, MDM is turned off. Start with a small batch of hosts before renewing a whole fleet.

## Troubleshooting

### Failed enrollments

If a host is restarted/shut down during macOS Setup Assistant, it will fail to enroll to Fleet. Failed enrollments also happen if Fleet instance is down for an upgrade. When this happens, sometimes hosts automatically restart setup. If that doesn't happen, the best practice is to remotely [wipe the host](https://fleetdm.com/guides/lock-wipe-hosts#wipe-a-host) if the host is connected to Wi-Fi. If it's not, you'll need physical access to [reinstall macOS from Recovery](https://support.apple.com/en-us/102655).

Failed enrollments also happen when the automatic enrollment profile isn't assigned in AB. Fleet surfaces failed automatic enrollment profile assignments on each host's **Host details** page:

1. If there is an active issue assigning a profile, the host's **MDM status** on the **Hosts** page shows an error icon. To list only hosts with AB issues, add `dep_profile_error=true` to the **Hosts** page URL.

2. Select a host and click on the **MDM status** to view details.

If a host shows an assignment time but no push time, the push didn't happen. To resolve, restart the host or run `sudo profiles renew -type enrollment` for remediation. If that doesn't work, contact [Fleet support](https://fleetdm.com/support). Customers may need to contact Apple support if an online host never has a push time.

How automatic enrollment profiles are assigned:

![Fleet-AB-workflow](https://fleetdm.com/images/articles/abm-assignment-workflow.jpg)

### Release a host from Apple Business

> Available in Fleet Premium

You can permanently release (disown) a host from Apple Business directly from Fleet. 
This calls Apple's Disown Device API and removes the device from your Apple Business account. 

**This action cannot be undone.** Once released, the device can no longer be automatically 
re-enrolled via Apple Business. The host will remain enrolled in Fleet until an admin manually 
unenrolls or wipes it.

**Prerequisites:**
- The host must be enrolled via Apple Business (DEP)
- You must be a global admin or fleet admin

**To release a host from Apple Business:**

1. Navigate to the **Host details** page for the host.

2. Select **Actions > Release from Apple Business**.

3. Confirm the action in the modal.

**To release multiple hosts via API:**

`POST /api/v1/fleet/hosts/release_ab`

See the [REST API documentation](https://fleetdm.com/docs/rest-api/rest-api#release-host-from-ab) 
for details.

> **Note:** Releasing a host from Apple Business does not unenroll it from Fleet or wipe it. 
> Admins must manually unenroll or wipe the host after releasing.

### Re-enrolling Apple Business hosts

When an Apple Business host re-enrolls in Fleet (e.g., after a wipe or OS reinstall), Fleet automatically:
  - Cancels pending MDM commands, script runs, and software installs
  - Clears completed commands, scripts, and software from the previous enrollment
  - Resets host labels

This means you **do not need to delete** an Apple Business host from Fleet before re-enrolling it. Fleet handles clearing stale state automatically.

> This automatic state clearing does not apply to hosts undergoing Apple Business MDM migration. During migration, the host's existing state (labels, pending activity) is preserved to ensure a seamless transition from your previous MDM solution.

> For AB hosts, you do not need to delete the host from Fleet before re-enrolling. Fleet automatically clears pending and completed commands, scripts, software installs, and labels when the host re-enrolls. See [Re-enrolling AB hosts](#re-enrolling-ab-hosts).

### Re-enrolling after a logic board replacement

When a Mac's logic board is replaced, the Mac keeps its serial number but gets a new hardware UUID. If the Mac is assigned to Fleet in Apple Business (AB), automatic enrollment fails during Setup Assistant with this error:

`Conflict: This device's serial number belongs to a host that's already enrolled. Delete the host or turn off MDM, then try again.`

Deleting the host in Fleet doesn't fix this on its own. While the Mac is still assigned to Fleet in AB, Fleet re-creates the host right away with its previous enrollment.

To re-enroll the Mac:

1. In AB, select **Devices > Inventory**, select the Mac, then select **Unassign Device Management**. Confirm, and wait for the activity to finish.

   > **Warning:** Use **Unassign Device Management**, not **Release from Organization** in AB or **Release from Apple Business** in Fleet. Releasing a Mac removes it from AB, so you have to erase it and add it back with Apple Configurator, and you can't manage its Activation Lock from AB. Apple also recommends not releasing devices that are sent to Apple for repair. [Learn more about releasing devices](https://support.apple.com/guide/business/axmec4d28461/web).

2. Wait for Fleet's next sync with AB, so Fleet sees the Mac is no longer assigned to it. By default, Fleet syncs with AB every minute ([`mdm.apple_dep_sync_periodicity`](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-apple-dep-sync-periodicity)).
3. In Fleet, go to **Hosts**, find the Mac by its serial number, and delete it.
4. In AB, select the Mac again, select **Assign Device Management**, and choose your Fleet server.
5. Wait for the next sync. The Mac appears in Fleet with **MDM status** set to "Pending".
6. If the Mac hasn't finished Setup Assistant, restart it and go through Setup Assistant again.
7. If the **Remote Management** pane doesn't appear, erase the Mac and start Setup Assistant again.

A fix that removes the need for these steps is tracked in [#60985](https://github.com/fleetdm/fleet/issues/60985).

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="zhumo">
<meta name="authorFullName" value="Mo Zhu">
<meta name="publishedOn" value="2024-07-02">
<meta name="articleTitle" value="Apple MDM setup">
<meta name="description" value="Learn how to turn on MDM features for Apple hosts in Fleet.">
