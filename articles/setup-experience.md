# Setup experience

_Available in Fleet Premium_

In Fleet, you can customize the out-of-the-box macOS, Windows, Linux, iOS, iPadOS, tvOS, and Android setup. 

This guide covers macOS, iOS, iPadOS, tvOS, and Android. Learn more about Windows and Linux in a [separate guide](https://fleetdm.com/guides/windows-linux-setup-experience).

Below is the end user experience for macOS. Check out the separate videos for [iOS](https://www.youtube.com/watch?v=bPtr3Qgp1JY), [iPadOS](https://www.youtube.com/watch?v=sK3ZR2iItJY), and [Android](https://www.youtube.com/watch?v=-zB1zgtGAMs).

<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/BU0Q_8cQXuw?si=2N6abC9y1mEpFlzI" frameborder="0" allowfullscreen></iframe>
</div>

## Users

- [End user authentication](#end-user-authentication)
- [End user license agreement (EULA)](#end-user-license-agreement-eula)
- [End user account](#end-user-account)
- [Managed account](#managed-account)
- [Platform SSO](#platform-sso)

In **Controls > Setup experience > Users**, you can require end users to authenticate with your identity provider (IdP), choose the end user's account type, and create a managed account.

### End user authentication

You can require IdP authentication during automatic enrollment (ADE) for Apple (macOS, iOS, iPadOS) hosts and manual enrollment for personal (BYOD) iOS, iPadOS, and Android hosts. IdP authentication is also supported on [Windows and Linux](https://fleetdm.com/guides/windows-linux-setup-experience). End users can use passkeys, such as YubiKeys, with macOS hosts during the authentication process.

> Apple TVs (tvOS) always enroll without IdP authentication, including in fleets that require it. tvOS can't complete IdP authentication during Setup Assistant.

1. Create a new SAML app in your IdP. In your new app, use `https://<your_fleet_url>/api/v1/fleet/mdm/sso/callback` for the SSO URL. If this URL is set incorrectly, end users won't be able to enroll. On iOS hosts, they'll see a "This screen size is not supported yet" error message.

2. In your new SAML app, set **Name ID** to email (required). Fleet will trim this email and use it
   to populate the macOS local account **Account Name**. For example, a
   "johndoe@example.com" email will turn into a "johndoe" account name.

> If the host is restarted during automatic enrollment (DEP), the macOS local account fields won't be populated with the user's IDP email and username.

3. Make sure your end users' full names are set to one of the following attributes (depends on IdP): `name`, `displayname`, `cn`, `urn:oid:2.5.4.3`, or `http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name`. Fleet will automatically populate the macOS local account **Full Name** with any of these.

4. In Fleet, configure your IdP by heading to **Settings > Integrations > Authentication (SSO) > End users**. Then, enable IdP authentication by heading to **Controls > Setup experience > Users** and checking **Require IdP authentication**. Alternatively, you can use [Fleet's GitOps workflow](https://fleetdm.com/docs/configuration/yaml-files) to configure your IdP integration and enable IdP authentication.

To keep end users from changing the **Account Name** and **Full Name** that Fleet fills in, check **Lock end user info** (macOS only).

> **Require IdP authentication** is configured per fleet. When [enrolling mobile devices](https://fleetdm.com/guides/enroll-hosts#mobile-devices) using an enrollment link, make sure the `enroll_secret` in the link's URL belongs to the fleet where you turned on **Require IdP authentication**.

> If you've already configured [single sign-on
> (SSO)](https://fleetdm.com/docs/deploy/single-sign-on-sso) in Fleet, you still want to create a
> new SAML app for IdP authentication. This way, only Fleet users can log in to Fleet.

If you use Okta, also see [Okta FastPass during end user authentication](#okta-fastpass-during-end-user-authentication). If an automatic enrollment is rejected after you turn on IdP authentication, see [Rejected automatic enrollments](#rejected-automatic-enrollments).

### End user license agreement (EULA)

To require an end user agreement, in Fleet, head to **Settings > Integrations > MDM > End user license agreement (EULA)** or use the [Fleet API](/docs/rest-api/rest-api#create-eula). Setup experiences between macOS and Windows differ, which is why you need to upload different file types for each platform.

- **macOS**: Upload a PDF. The end user license agreement (EULA) is displayed for macOS hosts that automatically enroll via Apple Business (AB). Use the [Fleet API](/docs/rest-api/rest-api#create-eula) to upload, view, or delete it.
- **Windows**: Upload a markdown file (512 KB max, HTML is limited to tables and text styles). The terms and conditions are displayed for Windows hosts that enroll via Microsoft Entra. Use the [Fleet API](/docs/rest-api/rest-api#create-eula) to upload, view, or delete it. If no custom terms are uploaded, Fleet uses a default terms of service page.

### End user account

During setup, the end user's local account is created as either an **admin** or **standard** account. The account type determines what the end user can do on their device.

#### Standard vs. admin accounts

| Capability | Admin | Standard |
| --- | --- | --- |
| Install system-wide software | ✅ |  |
| Change system settings (e.g. network, firewall, date/time) | ✅ |  |
| Create, modify, or delete other user accounts | ✅ |  |
| Access and modify all files on the device | ✅ |  |
| Run applications from their own user space | ✅ | ✅ |
| Use peripherals and personal settings | ✅ | ✅ |

These capabilities apply across macOS, Windows, and Linux. On all three platforms, standard accounts are restricted from making system-level changes, while admin accounts have full control over the device.

#### OS default account types

Each operating system assigns a default account type when a user account is created during initial device setup:

| Platform | Default account type |
| --- | --- |
| macOS | Admin |
| Windows | Admin |
| Linux | Standard |

> Many organizations prefer standard accounts for end users to reduce the attack surface and prevent accidental system-level changes. Fleet lets you override the OS defaults to enforce this.

#### Controlling account type with Fleet

Fleet's `macos_end_user_local_account_type` setting lets you enforce either `admin`, `standard`, or `none` as the account type for the end user's local account on macOS hosts that automatically enroll via Apple Business (AB). Learn how to enforce standard accounts on Windows hosts in the [Windows MDM guide](https://fleetdm.com/guides/windows-mdm-setup#force-a-standard-user-account).

How to enforce account types on macOS hosts:

1. Head to **Controls > Setup experience > Users** under the **macOS** tab.

2. Under the **End user account**, choose **Admin**, **Standard**, or **Skip (no account)** for the end user account type.

To configure via GitOps, set `macos_end_user_local_account_type` under `controls.setup_experience`. It requires `macos_managed_local_account_enabled` to be `true`:

```yaml
controls:
  setup_experience:
    macos_managed_local_account_enabled: true
    macos_end_user_local_account_type: "standard"
```

Valid values are `"admin"`, `"standard"`, and `"none"`. When set to `"standard"`, Fleet creates the end user's local account as a standard (non-admin) account during macOS setup, regardless of the OS default. When set to `"none"`, Fleet skips creating the end user's local account during macOS setup, leaving the device with only the managed local admin account provisioned by Fleet.

> This setting applies to macOS hosts that automatically enroll via Apple Business (AB). For Windows and Linux, account type is controlled by the operating system during setup.

> System-scoped profiles apply device-wide, including to any Fleet-managed local admin account. Admins are responsible for ensuring profile scope (`PayloadScope`) aligns with their intended targets.

### Managed account

Fleet can create a hidden admin account (`_fleetadmin`) with a unique password on each eligible host during setup. IT admins can use this account as a break-glass login for troubleshooting.

> The managed local account is only created during automatic enrollment (ADE). It is not created during [MDM migration](https://fleetdm.com/guides/mdm-migration). Wipe and re-enroll the Mac to get the account.

This feature is available for macOS hosts that automatically enroll via Apple Business (AB). Manually enrolled Macs are not supported. For Windows, see the [Windows and Linux setup experience guide](https://fleetdm.com/guides/windows-linux-setup-experience#managed-local-account-windows).

To enable managed local accounts:

1. In Fleet, head to **Controls > Setup experience > Users**, select the **macOS** tab, then choose **Create hidden admin**. Alternatively, use `macos_managed_local_account_enabled` in [Fleet's REST API](https://fleetdm.com/docs/rest-api/rest-api#update-setup-experience) or [GitOps](https://fleetdm.com/docs/configuration/yaml-files#setup-experience).

2. Wipe and re-enroll any existing Macs that should receive the account. Macs enrolled before the feature is turned on won't receive a managed account until they go through the setup experience again.

To view the password for a host's managed account, head to **Host details > Actions > Show managed account**. The password is unique per host and stored securely in Fleet.

To sign in as the managed account, and for how Fleet generates and rotates its password, see [Managed account details](#managed-account-details).

### Platform SSO

Fleet supports configuring Platform SSO (PSSO) for macOS hosts with the option to create a local user account during enrollment. For setup instructions, see the guide for your IdP: [Okta](https://fleetdm.com/guides/deploying-okta-platform-sso-with-fleet), [Microsoft Entra ID](https://fleetdm.com/guides/deploying-entra-platform-sso-with-fleet), or [Keycloak](https://fleetdm.com/guides/set-up-platform-sso-with-keycloak). PSSO can be used with or without [end user authentication](#end-user-authentication) enabled.

Fleet also supports using the Fleet Desktop app's built-in PSSO extension to achieve initial account provisioning during setup and password sync with any OAuth ROPG IdP for use cases where a native IdP PSSO integration is unavailable or is not configured. See [Deploying Apple Account Provisioning with Fleet](https://fleetdm.com/guides/deploying-apple-account-provisioning-with-fleet).

## Bootstrap package

- [Download or generate a package](#download-or-generate-a-package)
- [Sign the package](#sign-the-package)
- [Upload the package to Fleet](#upload-the-package-to-fleet)

Fleet supports installing a bootstrap package on macOS hosts that automatically enroll to Fleet. You can also install the bootstrap package on macOS hosts that turn on MDM manually by checking **Install during manual enrollment** in **Controls > Setup experience > Bootstrap package**.

Apple requires that your package is a [distribution package](https://fleetdm.com/learn-more-about/macos-distribution-packages). You can install software during out-of-the-box Windows and Linux setup. Learn more in [this separate guide](https://fleetdm.com/guides/windows-linux-setup-experience).

> Fleet will always deliver the command to install a bootstrap package before delivering commands for installing profiles. 

This enables installing tools like [Puppet](https://www.puppet.com/), [Munki](https://www.munki.org/munki/), or [Chef](https://www.chef.io/products/chef-infra) for configuration management and/or running custom scripts and installing tools like [DEP notify](https://gitlab.com/Mactroll/DEPNotify) to customize the setup experience for your end users.

By default, the bootstrap package isn't installed during [MDM migration](https://fleetdm.com/guides/mdm-migration), when a host is enrolled by running `sudo profiles renew -type enrollment`, or when a host turns on MDM manually. To change this, check these options in **Controls > Setup experience > Bootstrap package**:

- **Install during manual enrollment**: installs the bootstrap package on hosts that turn on MDM manually, rather than automatically via Apple Business. This includes re-enrollment.
- **Install during migration**: installs the bootstrap package on hosts assigned to Fleet in Apple Business that migrate from another MDM, including re-enrollment via `sudo profiles renew -type enrollment`.

Fleet's agent (fleetd) is also installed during [MDM migration](https://fleetdm.com/guides/mdm-migration), during manual enrollment, and when the enrollment profile is renewed manually by running `sudo profiles renew -type enrollment`. If you [deploy a custom agent](#manually-install-fleetd), fleetd won't be installed when the bootstrap package is.

The following are examples of what some organizations deploy using a bootstrap package:

* Munki client to install and keep software up to date on your Macs

* Puppet agent to run custom scripts on your Macs

* Custom scripts and several packages bundled into one bootstrap package using a tool like [InstallApplications](https://github.com/macadmins/installapplications) to install a base set of applications, set the Mac's background, and install the latest macOS update for the end user.

To add a bootstrap package to Fleet, we will do the following steps:

1. Download or generate a package

2. Sign the package

3. Upload the package to Fleet

4. Confirm package is uploaded

### Download or generate a package

Whether you have to download or generate a package depends on what you want to deploy using your bootstrap package:

* A single client or agent, like Munki or Puppet, can usually be downloaded from the tool's GitHub repository or website. For example, you can download Munki, the Munki client on their [releases page on GitHub](https://github.com/munki/munki/releases).

  > Packages deployed via bootstrap need to be signed. The packages on the official Munki release page above are not signed. You will either need to sign the   package yourself (see [Sign the package](#sign-the-package)) or use an already signed release from [MacAdmins Open Source](https://github.com/macadmins/munki-builds/releases).

* To deploy custom scripts, you need to generate a package. The [munkipkg tool](https://github.com/munki/munki-pkg) is a popular tool for generating packages.

Verify that the package is a distribution package:

1. Run the following commands to expand your package and look at the files in the expanded folder:

  ```bash
  $ pkgutil --expand package.pkg expanded-package
  $ ls expanded-package
  ```

  If your package is a distribution package you should see a `Distribution` file.

2. If you don't see a `Distribution` file, run the following command to convert your package into a distribution package.

  ```bash
  $ productbuild --package package.pkg distrbution-package.pkg
  ```

  Make sure your package is a `.pkg` file.

### Sign the package

To sign the package we need a valid Developer ID Installer certificate:

1. Login to your [Apple Developer account](https://developer.apple.com/account).

2. Follow [Apple's instructions to create a Developer ID Installer certificate](https://developer.apple.com/help/account/create-certificates/create-developer-id-certificates).

  > During step 3 in Apple's instructions, make sure you choose "Developer ID Installer." You'll need this kind of certificate to sign the package.

  Confirm that certificate is installed on your Mac by opening the **Keychain Access** application. You should see your certificate in the **Certificates** tab.

3. Run the following command in the **Terminal** application to sign your package with your Developer ID certificate:

  ```bash
  $ productsign --sign "Developer ID Installer: Your name (Serial number)" /path/to/package.pkg /path/to/signed-package.pkg
  ```

  You might be prompted to enter the password for your local account.

  Confirm that your package is signed by running the following command:

  ```bash
  $ pkgutil --check-signature /path/to/signed-package.pkg
  ```

  In the output you should see that your package has a "signed" status.

### Upload the package to Fleet

1. Head to the **Controls > Setup experience > Bootstrap package** page.

2. Choose which fleet you want to add the bootstrap package to by selecting the desired fleet in the fleets dropdown in the upper left corner.

3. Select **Upload** and choose your bootstrap package.

4. (Optional) Check **Install during manual enrollment** or **Install during migration** to also install the bootstrap package on hosts that turn on MDM manually or migrate from another MDM, then select **Save**.

To deploy your own fleetd instead of the one Fleet installs, see [Manually install fleetd](#manually-install-fleetd).

## Install software

- [Stop setup on failed software installs](#stop-setup-on-failed-software-installs)

You can install software during first time macOS, iOS, iPadOS, tvOS, Android, and [Windows and Linux setup](https://fleetdm.com/guides/windows-linux-setup-experience).

Currently, for macOS hosts, software is only installed on hosts that automatically enroll to Fleet via Apple Business (AB).

> For macOS, Fleet only installs setup experience software on newly enrolling, or re-enrolling, Macs (not during migration).

On Windows and Linux hosts, Fleet checks policies before installing setup experience software. If the host already passes the software's associated policies, the install is skipped. Learn more in the [Windows and Linux setup experience guide](https://fleetdm.com/guides/windows-linux-setup-experience#policies-are-checked-before-install). On macOS, iOS, iPadOS, tvOS, and Android, software is always installed.

Add setup experience software:

1. Click on the **Controls** tab in the main navigation bar,  then **Setup experience** > **Install software**.

2. Click **Add software**, then select or search for the software you want installed during the setup experience. On tvOS, you can select App Store apps and `.ipa` apps built for tvOS.

3. Press **Save** to save your selection.

To see the end user experience on iOS/iPadOS, check out the [iOS video](https://www.youtube.com/shorts/_XXNGrQPqys) and [iPadOS video](https://www.youtube.com/shorts/IIzo4NyUolM)

On company-owned Android hosts, add Chrome and other built-in Google apps with high-priority updates turned on, so they update right after setup. Learn how in the [app store apps guide](https://fleetdm.com/guides/install-app-store-apps#update-built-in-apps-after-setup).

Fleet retries failed installs automatically. Learn more in [Software install retries](#software-install-retries). Before you add App Store (VPP) apps or Python (`.py`) packages, see [App Store (VPP) apps in setup experience](#app-store-vpp-apps-in-setup-experience) and [Python (.py) packages on macOS](#python-py-packages-on-macos). If a host gets stuck, see [Host stuck during setup experience](#host-stuck-during-setup-experience).

### Stop setup on failed software installs

For macOS hosts, you can configure the setup experience to stop if any software item fails to install:

1. In **Controls > Setup experience > Install software > macOS**, select **Show advanced options**.

2. Check the **Cancel setup if software install fails** checkbox.

3. Select **Save**. 

When this feature is enabled, any failed software will immediately end the setup experience and instruct the end user to restart their Mac:

![screen shot of Fleet setup experience failed view](../website/assets/images/articles/setup-experience-failed-470x245@2x.png)

End users won't continue through setup experience unless they press Command (⌘) + Shift + X.

## Run script

To run a script during setup experience, add a script-only package (a .sh file uploaded as custom software) to the setup experience software list:

1. Upload your script (.sh file) as a custom package. Fleet uses the file contents as the install script.

2. Click on the **Controls** tab in the main navigation bar, then **Setup experience > Install software**.

3. Click **Add software**, then select or search for your script-only package.

4. Press **Save**.

> The **Run script** tab is hidden from **Controls > Setup experience**. You can still open the page directly at `https://<fleet-server-url>/controls/setup-experience/run-script`.

> Setup experience software installs alphabetically (by name unless custom display name is added), one at a time. Software won't appear in the upcoming activity until the previous install is complete (success or fail).

To learn when the setup experience ends, see [Exiting the setup experience](#exiting-the-setup-experience). For software and scripts that run automatically during setup, see [Automatic installs and scripts during setup](#automatic-installs-and-scripts-during-setup).

## Setup Assistant

- [Create an automatic enrollment profile](#create-an-automatic-enrollment-profile)
- [Upload the profile to Fleet](#upload-the-profile-to-fleet)
- [Test the custom Setup Assistant](#test-the-custom-setup-assistant)

When an end user unboxes their new Apple device, or starts up a freshly wiped device, they're presented with the Setup Assistant. Here they see panes that allow them to configure accessibility, appearance, and more.

In Fleet, you can customize the Setup Assistant by using an automatic enrollment profile. Fleet uses [these options](https://github.com/fleetdm/fleet/blob/cf6343cbd4d02ce92df13339aca78cba2f5b43ff/server/mdm/apple/apple_mdm.go#L96-L126) by default. See all options in the [Apple docs](https://developer.apple.com/documentation/devicemanagement/profile).

To customize the Setup Assistant, we will do the following steps:

1. Create an automatic enrollment profile.

2. Upload the profile to Fleet.

3. Test the custom Setup Assistant.

> [Automatic enrollment profile delivery can take up to ten minutes](https://github.com/fleetdm/fleet/issues/27854#issuecomment-2811275551).

### Create an automatic enrollment profile

1. Download Fleet's example automatic enrollment profile by navigating to [the example](https://fleetdm.com/example-dep-profile) and clicking the **Download** icon.

2. Open the automatic enrollment profile and replace the `profile_name` key with your organization's name.

3. View the list of Setup Assistant properties (panes) [here in Apple's Device Management documentation](https://developer.apple.com/documentation/devicemanagement/skipkeys) and choose which panes to hide from your end users.

4. In your automatic enrollment profile, edit the `skip_setup_items` array so that it includes the panes you want to hide.

  > You can modify properties other than `skip_setup_items`. See [Apple's profile documentation](https://developer.apple.com/documentation/devicemanagement/profile) for valid fields.
    The `await_device_configured` option is always set to `true` to allow Fleet to take actions like running scripts and installing software packages during the enrollment process.
    If you'd like to release devices manually, you can check the "Release device manually" option in Setup experience > Setup Assistant > Show advanced options.

### Upload the profile to Fleet

1. Head to the **Controls > Setup experience > Setup Assistant** page.

2. Choose which fleet you want to add the profile to by selecting the desired fleet in the fleets dropdown in the upper left corner.

3. Select **Add profile** and choose your profile package.

### Test the custom Setup Assistant

Testing requires a test Mac that is present in your Apple Business (AB) account. We will wipe this Mac and use it to test the custom Setup Assistant.

1. Wipe the test Mac by selecting the Apple icon in top left corner of the screen, selecting **System Settings** or **System Preference**, and searching for "Erase all content and settings." Select **Erase All Content and Settings**.

2. In Fleet, navigate to the Hosts page and find your Mac. Make sure that the host's **MDM status** is set to "Pending."

  > New Macs purchased through Apple Business appear in Fleet with MDM status set to "Pending." See our [automatic enrollment guide](https://fleetdm.com/guides/macos-mdm-setup#apple-business-manager) for more information.

3. Transfer this host to a test fleet by selecting the checkbox to the left of the host and selecting **Transfer** at the top of the table. In the modal, choose the test fleet and select **Transfer**.

4. Boot up your test Mac and complete the custom out-of-the-box setup experience.

## Replace the Fleet logo

To replace the Fleet logo in the setup experience window with your organization's logo:

1. Go to **Settings** > **Organization settings** > **Organization info**.

2. Add URLs to your logos in the **Organization avatar URL (for dark backgrounds)** and **Organization avatar URL (for light backgrounds)** fields.

3. Press **Save**.
 
> See [configuration documentation](https://fleetdm.com/docs/configuration/yaml-files#org-info) for recommended logo sizes.

## Advanced

- [Okta FastPass during end user authentication](#okta-fastpass-during-end-user-authentication)
- [Rejected automatic enrollments](#rejected-automatic-enrollments)
- [Managed account details](#managed-account-details)
- [Manually install fleetd](#manually-install-fleetd)
- [Software install retries](#software-install-retries)
- [App Store (VPP) apps in setup experience](#app-store-vpp-apps-in-setup-experience)
- [Python (.py) packages on macOS](#python-py-packages-on-macos)
- [Host stuck during setup experience](#host-stuck-during-setup-experience)
- [Exiting the setup experience](#exiting-the-setup-experience)
- [Automatic installs and scripts during setup](#automatic-installs-and-scripts-during-setup)
- [swiftDialog](#swiftdialog)

### Okta FastPass during end user authentication

If your organization uses Okta, create a dedicated [app sign-in policy](https://help.okta.com/oie/en-us/content/topics/identity-engine/policies/about-app-sign-on-policies.htm) on this SAML app that disallows FastPass. During automatic enrollment (ADE), Fleet end-user authentication runs before Okta Verify is installed, but Okta still offers **Use Okta FastPass**. **Open Okta Verify** then does nothing. If Okta Verify is already present (for example, during an MDM migration), the FastPass pop-up can appear behind **Retrieving enrollment profile**, preventing the user from completing FastPass and causing enrollment to get stuck.

### Rejected automatic enrollments

When **Require IdP authentication** is turned on for a fleet, Fleet only accepts automatic enrollments (ADE) where the end user signs in with your IdP. Fleet rejects enrollments that present the fleet's static enrollment token instead. Apple TVs (tvOS) are the exception: an Apple TV assigned to Fleet in Apple Business enrolls without IdP authentication.

> If an Apple TV was assigned to Fleet in Apple Business before you upgraded to Fleet 5.1, Fleet rejects its enrollment in a fleet that requires IdP authentication. Before you reset or re-enroll the Apple TV, transfer it to a fleet that doesn't require IdP authentication. You only need to do this once. Afterward, you can transfer it back or turn on **Require IdP authentication** for that fleet. If its enrollment is rejected first, the Apple TV stays stuck in Setup Assistant, and reassigning it in Apple Business doesn't fix it.

The static enrollment token is the token in the automatic enrollment (ADE) profile URL that Fleet uses for fleets without Require IdP authentication. When IdP authentication is required, the end user instead gets a one-time enrollment URL after signing in with your IdP. Hosts that are already enrolled aren't affected.

This can happen when:

- A device was assigned to a different fleet in Apple Business (AB), downloaded that fleet's static enrollment URL, and was then transferred to a fleet with **Require IdP authentication** turned on.
- **Require IdP authentication** was turned on after the device already downloaded the static enrollment URL.

When Fleet rejects an enrollment, the activity feed shows "Fleet rejected an automatic enrollment for {host} because IdP authentication is required." On the host's **Activity** card, select **Show details** to see an explanation of the rejection. Repeated rejections within 12 hours don't create additional activity.

#### Reactivate the device

The device has to go through IdP sign-in to enroll:

- **Mac:** Erase the Mac and go through Setup Assistant again. The IdP sign-in page appears at Remote Management. On a Mac that's already set up, running `sudo profiles renew -type enrollment` may also re-trigger automatic enrollment.
- **iPhone or iPad:** Restore the device in DFU mode, then go through Setup Assistant again.

### Managed account details

#### Sign in as the managed account

**macOS**

> The managed account is hidden from the macOS login window. To log in as `_fleetadmin`, click **Other** on the login window (or press the username field) and type the username and password manually.

> The managed account does not have a Secure Token. To access a FileVault-encrypted disk, first unlock it using the [escrowed recovery key](https://fleetdm.com/guides/macos-mdm-setup#disk-encryption), then log in as `_fleetadmin` at the login window.

> On macOS 15.7, if the end user account type is set to **Standard** or **Skip (no account)**, FileVault cannot be enabled locally through System Settings by the managed local account. To encrypt the disk, [enforce disk encryption via Fleet](https://fleetdm.com/guides/enforce-disk-encryption) instead. This issue does not affect macOS 26.

**Windows**

> The managed account is hidden from the Windows sign-in screen. To log in as _fleetadmin, select **Other user** on the sign-in screen and enter the username and password manually.

#### Password complexity

Fleet generates a cryptographically random password for each host's managed local account. The password is formatted as six groups of four characters separated by hyphens (for example, `A3BC-D5EF-GH7J-KL9M-NP2Q-RS4T`) so it can be read aloud and typed at a login prompt.

The following character classes are used. Characters that are easily confused when transcribed by hand (`0`/`O`/`o` and `1`/`I`/`l`) are omitted:

| Platform | Character classes | Alphabet size |
| --- | --- | --- |
| macOS | Digits (`23456789`) + uppercase (`ABCDEFGHJKLMNPQRSTUVWXYZ`) | 32 |
| Windows | Digits + uppercase + lowercase (`abcdefghijkmnpqrstuvwxyz`) | 56 |

Each generated password is guaranteed to contain at least one character from every enabled class.

#### Password rotation

Fleet rotates the managed local account password by sending an MDM command to the host. Rotation can be triggered manually by clicking **Rotate password** in the managed account modal, or automatically after the password is viewed.

> Shortly after a host enrolls via DEP, the managed account's UUID may not yet be known to Fleet. In this case, password rotation is **deferred** until Fleet receives the UUID (typically after the host completes its first check-in). Any pending rotation will proceed automatically once the UUID is available.

A manual rotation cancels any active auto-rotation timer for that host.

### Manually install fleetd

By default, Fleet's agent (fleetd) is automatically installed during automatic enrollment (ADE) on macOS hosts. To deploy a custom fleetd agent on macOS hosts that automatically enroll, you can use a bootstrap package. If **Install during manual enrollment** is checked, the custom agent is also deployed on hosts that turn on MDM manually.

How to deploy a custom fleetd:

1. Generate your fleetd package by running the command `fleetctl package`, ensuring you do **not**
   use the `--use-system-configuration` flag.

2. Add fleetd to your bootstrap package. To customize fleetd further, you can also add a script to modify fleetd's [launchd template](https://github.com/fleetdm/fleet/blob/fleet-v4.66.0/orbit/pkg/packaging/macos_templates.go#L96).

3. In Fleet, head to **Controls > Setup Experience > Bootstrap package** and add your bootstrap package. Select **Advanced options**, check **Deploy custom agent**, and then select **Save**.

4. Once **Deploy custom agent** is checked, instead of using the **Install software** option, include your software in the bootstrap package.

If you deploy a custom fleetd, also add the software and scripts you want to install/run during out-of-the-box macOS setup to your bootstrap package. Fleet won't install the software configured in [Install software](#install-software).

### Software install retries

For macOS, Windows, and Linux hosts, custom packages and Fleet-maintained app installs are automatically attempted up to 3 times (1 initial attempt + 2 retries) to handle intermittent network issues or temporary failures. When Fleet retries, IT admins can see error messages for all attempts in the **Host details > Activity** card. The end user only sees an error message if the third, and final, attempt fails.

For App Store (VPP) apps, VPP app installs are automatically attempted up to 4 times (1 initial attempt + 3 retries).

### App Store (VPP) apps in setup experience

App Store (VPP) apps are installed by Apple. Fleet sends an [InstallApplication](https://developer.apple.com/documentation/devicemanagement/install-application-command) MDM command, and the device downloads and installs the app from the App Store. As a result, VPP installs during setup depend on Apple's services and the device's connection to the App Store while it's still in Setup Assistant.

Because Apple performs the install, things outside Fleet's control, such as an App Store or Apple Business outage, `InstallApplication` throttling, an expired VPP token, or too few licenses for a paid app, can cause installs to fail or hang for every host at once. Fleet retries automatically (up to 4 attempts, waiting 10 minutes each time to verify), but retries won’t help while Apple itself is unavailable, and until an install finishes, the end user waits at the Setup Assistant screen.

To reduce these risks:

- Only add apps that end users need before their first login. Deliver everything else after enrollment using [automatic install](https://fleetdm.com/guides/automatic-software-install-in-fleet), which runs in the background and doesn't hold the device in Setup Assistant.
- Keep the setup experience software list short. Each item extends setup time.
- Before a large rollout, confirm your VPP token is valid. For paid apps, also confirm you have enough available licenses. Free apps don't need this check.
- If available, choose Fleet-maintained app over App Store (VPP) app for better control

### Python (.py) packages on macOS

A new Mac doesn't include a Python interpreter. Python comes with Apple's Command Line Tools (CLT). Without CLT, `.py` packages in setup experience fail with an `xcode-select: error: No developer tools were found` error.

To run `.py` packages during setup experience, install CLT first:

1. Save the script below as a `.sh` file and [add it as a custom package](https://fleetdm.com/guides/deploy-software-packages).
2. Give the package a name that sorts before your `.py` packages, for example "1. Install Python". Fleet installs setup experience software alphabetically, by display name or by title if there's no display name.
3. Add both the `.sh` package and your `.py` packages to setup experience.

```sh
#!/bin/sh
# Installs Command Line Tools without a GUI session, so /usr/bin/python3 works for .py packages.
# Same mechanism as Homebrew's installer: the in-progress flag makes softwareupdate offer Command Line Tools.

if /usr/bin/xcode-select -p >/dev/null 2>&1 && [ -x /Library/Developer/CommandLineTools/usr/bin/python3 ]; then
  echo "Command Line Tools already installed"
  exit 0
fi

flag=/tmp/.com.apple.dt.CommandLineTools.installondemand.in-progress
/usr/bin/touch "$flag"
trap '/bin/rm -f "$flag"' EXIT

label=$(/usr/sbin/softwareupdate -l 2>/dev/null |
  /usr/bin/grep -B 1 -E 'Command Line Tools' |
  /usr/bin/awk -F'*' '/^ *\*/ {print $2}' |
  /usr/bin/sed -e 's/^ *Label: //' -e 's/^ *//' |
  /usr/bin/sort -V |
  /usr/bin/tail -n1)

if [ -z "$label" ]; then
  echo "softwareupdate did not offer Command Line Tools"
  exit 1
fi

echo "Installing $label"
/usr/sbin/softwareupdate -i "$label" --verbose || exit 1
/usr/bin/xcode-select --switch /Library/Developer/CommandLineTools || exit 1
/Library/Developer/CommandLineTools/usr/bin/python3 --version || exit 1
```

CLT is about a 520 MB download and takes a few minutes to install, so expect setup to take longer. Use a package, not the setup experience [script](#run-script), because the script runs after all software is installed.

On macOS 27, CLT includes Python 3.9.6. `.py` packages that need a newer Python version will still fail.

### Host stuck during setup experience

If a host gets stuck, you can send the [`DeviceConfigured`](https://developer.apple.com/documentation/devicemanagement/device-configured-command) command using Fleet's [Run MDM command](https://fleetdm.com/docs/rest-api/rest-api#run-mdm-command) API to let the end user through.

Generate a `CommandUUID` by running `uuidgen` on macOS, Linux, or use an online [UUID Generator](https://www.uuidgenerator.net/), and use the following example:

```
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Command</key>
    <dict>
        <key>RequestType</key>
        <string>DeviceConfigured</string>
    </dict>
    <key>CommandUUID</key>
    <string>REPLACE-WITH-A-UUID</string>
</dict>
</plist>
```
You can then send this command using [`fleetctl`](https://fleetdm.com/guides/fleetctl), or via the API.

- `fleetctl mdm run-command --hosts <hostname-or-serial-or-uuid> --payload <path-to-plist>`
- `POST /api/v1/fleet/commands/run`

### Exiting the setup experience

The Fleet setup experience for macOS will exit if any of the following occurs:

* All setup steps complete successfully.
* All setup steps complete, including failed installs, with the "Cancel setup if software install fails" option _not_ enabled (see [Stop setup on failed software installs](#stop-setup-on-failed-software-installs)).
* The user presses Command (⌘) + Shift + X at any time during the setup process.

> If the end user is stuck, you can send the [DeviceConfigured](https://developer.apple.com/documentation/devicemanagement/device-configured-command) using Fleet's [Run MDM command](https://fleetdm.com/docs/rest-api/rest-api#run-mdm-command) API to let the user through.

### Automatic installs and scripts during setup

Currently, software that [automatically installs](https://fleetdm.com/guides/automatic-software-install-in-fleet) and scripts that [automatically run](https://fleetdm.com/guides/policy-automation-run-script) are also installed and run during Setup Assistant but won't appear in the window. Automatic software and scripts may run before or after the setup experience software/script. They aren't installed/run in any particular order.

### swiftDialog

Fleet only deploys [swiftDialog](https://github.com/swiftDialog/swiftDialog) during setup experience if there is setup experience [software](#install-software), and the [end user migration workflow](https://fleetdm.com/guides/mdm-migration#end-user-workflow). After setup experience and migration, swiftDialog stays installed.

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="noahtalerman">
<meta name="authorFullName" value="Noah Talerman">
<meta name="publishedOn" value="2026-04-15">
<meta name="articleTitle" value="Setup experience">
<meta name="description" value="Customize the out-of-the-box macOS, Windows, Linux, iOS, iPadOS, tvOS, and Android setup">
