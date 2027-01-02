# Windows zero touch without Entra or Autopilot

Zero touch with Fleet signs the end user in with your identity provider (IdP) and installs their software before they reach the Windows desktop. It doesn't use Windows Autopilot, so it doesn't need Microsoft Entra ID. The video below shows what end users see.

You prepare each computer with a [provisioning package](https://fleetdm.com/guides/preinstall-fleets-agent-on-windows-with-a-provisioning-package) and an `Unattend.xml` file, or a partner does it for you. You can also capture a prepared computer as an image to keep deploying it, or give the image to your OEM to flash computers quickly. A Fleet factory image is [coming soon](https://github.com/fleetdm/fleet/issues/57617).

<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/pir9jn_gBxQ" allowfullscreen></iframe>
</div>

## What's new

Before Fleet 5.1.0, a provisioning package only installed Fleet's agent (fleetd). The end user created their own Windows account during setup, and software installed after they signed in. Now the package also signs the end user in with your IdP and installs their software before they reach the desktop.

## Still no Entra ID

Zero touch with Fleet doesn't use Windows Autopilot, so it doesn't need Microsoft Entra ID.

With Fleet, the computer arrives with fleetd already on it, so it knows where to enroll. Your IdP confirms who the end user is, whether that's Okta, Google Workspace, Microsoft Entra ID, or another IdP Fleet supports.

## Prerequisites

- Fleet Premium 5.1.0 or later, with [Windows MDM turned on](https://fleetdm.com/guides/windows-mdm-setup).
- Your IdP connected in **Settings > Integrations > Authentication (SSO) > End users**. If you haven't connected an IdP, end users see an error during setup.
- Windows 11 Pro or Enterprise.
- Everything in the provisioning package guide's [prerequisites](https://fleetdm.com/guides/preinstall-fleets-agent-on-windows-with-a-provisioning-package#prerequisites).

> **Note:** If you use Okta, make sure the [app sign-in policy](https://help.okta.com/oie/en-us/content/topics/identity-engine/policies/about-app-sign-on-policies.htm) on your Fleet SAML app allows an Okta Verify code or push. A policy that only allows phishing-resistant factors can't be completed during setup, because Okta Verify isn't installed on the computer yet, so Okta Verify FastPass isn't available.

> **Note:** Make sure computers aren't registered in Windows Autopilot, including by your OEM at purchase, because Windows can start the Autopilot sign-in instead of Fleet's setup after a wipe. This can also be prevented by using **Actions > Reset** instead, which wipes the host and keeps the zero-touch files in place.

## Step 1: Set up the fleet for new computers

Choose the fleet new computers should join, then set up what happens on first boot.

1. Select the fleet from the fleet dropdown.
2. Optional: go to **Controls > Setup experience > Users** and, under **End user authentication**, check **Require IdP authentication**.
   > **Note:** Computers set up with this guide always require end users to sign in with your IdP, whether or not **Require IdP authentication** is checked.
3. Go to **Controls > Setup experience > Install software**, select the **Windows** tab, and add the software every end user should have on day one.
4. Optional: go to **Controls > OS settings > Disk encryption** and turn on disk encryption. Fleet turns on BitLocker during setup and stores the recovery key.

Learn more in the [Windows and Linux setup experience guide](https://fleetdm.com/guides/windows-linux-setup-experience).

## Step 2: Build the provisioning package

Follow the provisioning package guide from [Create the provisioning package](https://fleetdm.com/guides/preinstall-fleets-agent-on-windows-with-a-provisioning-package#create-the-provisioning-package) through [Export the package](https://fleetdm.com/guides/preinstall-fleets-agent-on-windows-with-a-provisioning-package#export-the-package).

## Step 3: Create an Unattend.xml file

An `Unattend.xml` file creates a required account so that the logon screen loads, and to tell Windows which pages to skip during out of box experience (OOBE). To author one, use [Windows System Image Manager](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/wsim/windows-system-image-manager-technical-reference), which is part of the Windows Assessment and Deployment Kit (ADK).

This example hides five Windows setup pages.

| Setting | Page Windows hides |
|---|---|
| `HideEULAPage` | Microsoft Software License Terms |
| `HideOEMRegistrationScreen` | OEM registration |
| `HideOnlineAccountScreens` | Sign in with a Microsoft account |
| `HideLocalAccountScreen` | Create a local account |
| `ProtectYourPC` | Help protect your computer and improve Windows automatically |

```xml
<?xml version="1.0" encoding="utf-8"?>
<unattend xmlns="urn:schemas-microsoft-com:unattend" xmlns:wcm="http://schemas.microsoft.com/WMIConfig/2002/State">
  <settings pass="oobeSystem">
    <component name="Microsoft-Windows-Shell-Setup" processorArchitecture="amd64" publicKeyToken="31bf3856ad364e35" language="neutral" versionScope="nonSxS">
      <OOBE>
        <HideEULAPage>true</HideEULAPage>
        <HideOEMRegistrationScreen>true</HideOEMRegistrationScreen>
        <HideOnlineAccountScreens>true</HideOnlineAccountScreens>
        <HideLocalAccountScreen>true</HideLocalAccountScreen>
        <ProtectYourPC>3</ProtectYourPC>
      </OOBE>
      <UserAccounts>
        <LocalAccounts>
          <LocalAccount wcm:action="add"><Name>_fleetsetup</Name><Description>Temporary account for Fleet zero-touch setup</Description><Group>Administrators</Group><Password><Value>PLACEHOLDER</Value><PlainText>true</PlainText></Password></LocalAccount>
        </LocalAccounts>
      </UserAccounts>
    </component>
  </settings>
</unattend>
```

> **Note:** For Arm computers, change `processorArchitecture="amd64"` to `processorArchitecture="arm64"`. Windows skips the component on Arm computers if the architecture doesn't match.

> **Note:** Leave the `_fleetsetup` password as `PLACEHOLDER`. Early in setup, fleetd replaces it with a random password, and it deletes the account when setup ends.

See Microsoft's [OOBE settings](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/unattend/microsoft-windows-shell-setup-oobe) for every page you can hide and the other values each setting accepts.

> **Note:** Don't hide the Join Wireless Network page (`HideWirelessSetupInOOBE`) unless the computers connect with Ethernet. End users need a network connection to sign in.

## Step 4: Put the files on the computers

Windows reads `Unattend.xml` before the first setup screen, so copy both files to each computer before anyone turns Windows on for the first time. To do this, start the computer in Windows PE (WinPE), a small version of Windows that runs from a USB drive.

1. Create a bootable WinPE USB drive by following Microsoft's [WinPE: Create USB bootable drive](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/winpe-create-usb-bootable-drive).
2. Copy the `.ppkg` file and `Unattend.xml` to the USB drive.
3. Turn on the computer and start it from the USB drive.
4. In WinPE, find the drive letter of the drive that has the `Windows` folder. [WinPE changes drive letters](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/winpe-identify-drive-letters) each time it starts, so the Windows drive isn't always `C:`.
5. Copy the files to these locations on that drive:
   - The `.ppkg` file to `\ProgramData\Microsoft\Provisioning\`.
   - `Unattend.xml` to `\Windows\Panther\Unattend\`.
6. Turn off Smart App Control. Replace `W:` with the drive letter from point 4:
   ```
   reg load HKLM\OfflineSystem W:\Windows\System32\config\SYSTEM
   reg add HKLM\OfflineSystem\ControlSet001\Control\CI\Policy /v VerifiedAndReputablePolicyState /t REG_DWORD /d 0 /f
   reg unload HKLM\OfflineSystem
   ```
   > **Note:** A clean install of Windows 11 starts Smart App Control in evaluation mode, which can stop fleetd from installing the first time the computer turns on. Windows puts Smart App Control back in evaluation mode when you reset the computer from Fleet. In Fleet's testing, fleetd still installed after a reset.
7. Shut down the computer by running `wpeutil shutdown`.

> **Note:** Don't turn the computer on again after you shut it down. The end user turns it on for the first time.

If your OEM or partner prepares the computers, give them both files, these locations, and the commands that turn off Smart App Control.

## Optional: Make an image

After you place the files on a computer, you can capture it as an image to keep deploying the same setup. Your OEM can also load the image at the factory to flash computers quickly. Changes you make to the fleet in Step 1, like adding software, apply to every new computer that enrolls right away. You don't need a new image.

## What end users see

1. They turn on the computer and connect to Wi-Fi.
2. Windows shows **Setting up your device** and Fleet's **Authentication required** page. They select **Sign in**, which opens your IdP's sign-in page.
3. They sign in with their work account.
4. Fleet installs their software and shows progress on screen.
5. They choose a password for their new Windows account. Windows signs them in.

> **Note:** A Windows password that matches the end user's IdP password is coming soon. Today, the end user chooses a new password at point 5 above.

Setup takes a few minutes, depending on how much software you add.

## Set up a computer again

To set up a computer that's already a host in Fleet again, for example for a new end user, go to the host's page and select **Actions > Reset**. Reset wipes the computer and keeps the zero-touch files in place. The next person who turns it on signs in with your IdP.

If you reimage the computer instead, delete its host in Fleet first.

> **Note:** Fleet doesn't start zero-touch setup on a computer that's already a host in Fleet unless you reset it from Fleet. This prevents another computer from taking over a host by copying its hardware UUID.

## Troubleshoot

**Windows stays on "Getting ready" before the first setup page**

Smart App Control is probably still in evaluation mode, so Windows never finishes installing fleetd. Reinstall Windows, then follow [Step 4](#step-4-put-the-files-on-the-computers) again, including the commands that turn off Smart App Control.

**The sign-in screen stays on "Getting this computer ready"**

Check that the computer is connected to the internet. If it is, the computer is probably already a host in Fleet, for example because it was reimaged without a reset. Delete the host in Fleet. The computer enrolls again and shows Fleet's **Authentication required** page within a few minutes.

**The computer shows "Device setup failed"**

A setup software install failed and **Cancel setup if software fails** is on for the fleet. Fix or remove the failing software, then select **Actions > Reset** on the host's page. Learn more about [canceling setup when software fails](https://fleetdm.com/guides/windows-linux-setup-experience#cancel-setup-if-software-fails-windows).

## Further reading

- [Autopilot without Autopilot: zero-touch Windows deployment with Fleet](https://fleetdm.com/articles/autopilot-without-autopilot)
- [Preinstall Fleet's agent on Windows with a provisioning package](https://fleetdm.com/guides/preinstall-fleets-agent-on-windows-with-a-provisioning-package)
- [Windows and Linux setup experience](https://fleetdm.com/guides/windows-linux-setup-experience)
- [Provision Windows devices with Fleet, Okta, and a partner](https://fleetdm.com/guides/provision-windows-devices-with-fleet-okta-and-a-partner)

<meta name="articleTitle" value="Windows zero touch without Entra or Autopilot">
<meta name="authorFullName" value="Luke Heath">
<meta name="authorGitHubUsername" value="lukeheath">
<meta name="publishedOn" value="2026-11-06">
<meta name="category" value="guides">
<meta name="description" value="Zero-touch Windows with Fleet can now sign end users in with your IdP and install software before their first sign-in. No Entra ID needed.">
