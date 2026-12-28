# Windows zero touch without Entra or Autopilot

Zero touch with Fleet creates the end user's account with their identity provider (IdP) information and installs their software before they reach the desktop. It doesn't use Windows Autopilot, so it doesn't require Microsoft Entra ID. The video below shows what end users see.

Use `fleetctl package --zero-touch` to make all of the files you need to prepare the device, or a partner does it for you. You can also capture a prepared computer as an image to keep deploying it, or give it to your OEM to flash computers quickly. A Fleet factory image is coming soon.

<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/pir9jn_gBxQ" allowfullscreen></iframe>
</div>

This guide is for devices that don't join Microsoft Entra ID during setup. If yours do, use [automatic enrollment or Windows Autopilot](https://fleetdm.com/guides/windows-mdm-setup#automatic-enrollment) instead.  If you have Autopilot or Entra and dream of saving on Microsoft licensing, keep reading.


## Prerequisites

- Fleet Premium 5.1.0 or later, with [Windows MDM turned on](https://fleetdm.com/guides/windows-mdm-setup) and your IdP connected. Zero-touch computers always require end users to sign in with your IdP, whether or not end user authentication is turned on for the fleet.
- Your IdP connected in **Settings > Integrations > Authentication (SSO) > End users**. If you haven't connected an IdP, end users see an error during setup.
- [`fleetctl`](https://fleetdm.com/guides/fleetctl#installing-fleetctl) 5.2.0 or later installed. Building the package on macOS or Linux also requires [Docker](https://docs.docker.com/get-docker).
- A USB drive.
- Target devices running Windows 10 or 11, before their first boot.

> **Note:** If you use Okta, make sure the [app sign-in policy](https://help.okta.com/oie/en-us/content/topics/identity-engine/policies/about-app-sign-on-policies.htm) on your Fleet SAML app allows an Okta Verify code or push. A policy that only allows phishing-resistant factors can't be completed during setup, because Okta Verify isn't installed on the computer yet, so Okta Verify FastPass isn't available.

> **Note:** Make sure computers aren't registered in Windows Autopilot, including by your OEM at purchase, because Windows can start the Autopilot sign-in instead of Fleet's setup after a wipe. This can also be prevented by using **Actions > Reset** instead, which wipes the host and keeps the zero-touch files in place.


## Step 1: Configure settings for the fleet

Learn how to configure setup experience in the [Windows and Linux setup experience guide](https://fleetdm.com/guides/windows-linux-setup-experience) to choose which software is installed during enrollment.

See our [disk encryption guide](https://fleetdm.com/guides/enforce-disk-encryption) for details on how to set up BitLocker, as well as our guide on [custom disk encryption profiles](https://fleetdm.com/guides/custom-disk-encryption-profiles).

> **Note:** Computers set up with zero-touch always require end users to sign in with your IdP, whether or not **Controls > Setup experience > Users > End user authentication > Require IdP authentication** is checked.


## Step 2: Build and copy the zero-touch package

### Build the zero-touch package

On the **Hosts** page, select the fleet, select **Add hosts**, then select the **Windows** tab. Leave **Type** set to **Workstation** and copy the command, add `--zero-touch` then run it. Here's an example:

```bash
fleetctl package --type=msi --zero-touch --enable-scripts --fleet-desktop --fleet-url=https://fleet.example.com --enroll-secret=YOUR_ENROLL_SECRET
```

`fleetctl` writes a folder to the current directory, for example `fleet-windows-amd64`. If you're logged in to `fleetctl` and the enroll secret belongs to a fleet, the name includes the fleet's name, like `fleet-windows-amd64-workstations`. To choose the name, add `--outfile=<folder name>` to the command. The name can't end in `.msi`.

> **Note:** For Arm-based Windows devices, add `--arch=arm64` and build a separate folder for them.

The folder contains these files:

- `fleet-zero-touch.ppkg`: a bundle with the zero-touch fleetd MSI.
- `Unattend.xml`: creates a temporary local account that zero-touch requires, and skips some setup pages.
> **Note:** Keep the `_fleetsetup` account and don't change its password. Early in setup, fleetd replaces the placeholder password with a random one, and it deletes the account automatically when setup ends.
- `easy-install.cmd`: copies the files where they need to go.

> **Warning:** `fleet-zero-touch.ppkg` contains your enroll secret. Keep the folder and the USB drive with IT, and rotate the enroll secret if the folder leaves your control.

> **Note:** After you rotate the enroll secret, build a new zero-touch package. Hosts you already set up stay enrolled, but they keep the old secret. They can't enroll again after a [reset](https://fleetdm.com/guides/lock-wipe-hosts#reset-a-host) until you set them up with the new package.


### Before copying the files

Windows reads `Unattend.xml` before the first setup screen, so copy the files to each computer before anyone turns Windows on for the first time.

To set which enrollment screens are skipped, edit `Unattend.xml`. Learn more in Microsoft's [OOBE settings](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/unattend/microsoft-windows-shell-setup-oobe).

> **Note:** Don't hide the Join Wireless Network page (`HideWirelessSetupInOOBE`) unless the computers connect with Ethernet. End users need a network connection to sign in.

If a vendor prepares your computers, give them the folder. They don't need to follow the next few headings. Skip to [step 3](#step-3-deploy-the-zero-touch-devices).

Follow these steps before the device boots into Windows for the first time.


### Boot into WinPE


1. Create a bootable Windows PE (WinPE) drive by following Microsoft's [WinPE: Create USB bootable drive](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/winpe-create-usb-bootable-drive).
2. Copy the zero-touch folder onto that drive.
3. Boot the zero-touch device into WinPE.
4. Find the drive letter of the USB drive that has the folder. [WinPE changes drive letters](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/winpe-identify-drive-letters) each time it starts.


### Easy mode

1. Switch to the drive that has the zero-touch folder, and `cd` to it. For example, if the drive is `D:` and the folder is `fleet-windows-amd64`, run:

```
D:
cd fleet-windows-amd64
```

2. Run `easy-install.cmd`.


### Manual mode

1. Find the drive letter of the drive that has the `Windows` folder. [WinPE changes drive letters](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/winpe-identify-drive-letters) each time it starts, so the Windows drive isn't always `C:`. Use this in place of `%WINDIR%` below.
2. Copy `fleet-zero-touch.ppkg` to `%WINDIR%\ProgramData\Microsoft\Provisioning\`.
3. Copy `Unattend.xml` to `%WINDIR%\Panther\Unattend\`.
4. Shut down the device by running `wpeutil shutdown`.

> **Note:** Don't turn the computer on again after you shut it down. The end user turns it on for the first time.


## Step 3: Deploy the zero-touch devices

After the device is powered off, don't turn it back on yourself. When the end user powers it on, they sign in with your identity provider (IdP), and Fleet sets up the device before they reach the desktop.

> **Note:** The device enrolls on its own. As soon as the end user connects it to Wi-Fi, fleetd checks in and completes enrollment, and anything you've set to install or configure automatically starts then.

> **Note:** Windows MDM [turns on after an end user signs in](https://fleetdm.com/guides/windows-mdm-setup#manual-enrollment). Until then, the host reports MDM as "Off", and configuration profiles stay queued.


## What end users see

1. They turn on the computer and connect to Wi-Fi.
2. Windows shows **Setting up your device** and Fleet's **Authentication required** page. They select **Sign in**, which opens your IdP's sign-in page.
3. They sign in with their work account.
4. Fleet installs their software and shows progress on screen.
5. They choose a password for their new Windows account and sign in.

> **Note:** A Windows password that matches the end user's IdP password is [coming soon](https://github.com/fleetdm/fleet/issues/57799).

Setup takes a few minutes, depending on how much software you add.

> **Note:** Fleet's sign-in page needs Microsoft Edge WebView2 Runtime 114 or later. If a computer's runtime is missing or older, Fleet's agent (fleetd) installs it once the end user connects to the network, so the sign-in page can take a few more minutes to appear, longer on a slow connection. To skip the wait, include a recent WebView2 Runtime in your Windows image. If you filter outbound traffic, allow `go.microsoft.com`, `msedge.sf.dl.delivery.mp.microsoft.com`, and the hosts Microsoft lists for Microsoft Edge updates. The agent uses the `HTTPS_PROXY` environment variable, not the Windows proxy settings. If WebView2 can't be installed within 20 minutes of the computer reaching Fleet, setup continues without the sign-in page.


## Optional: Make an image

After you place the files on a computer, you can capture it as an image to keep deploying the same setup. Your OEM can also load the image at the factory to flash computers quickly. Changes you make to the fleet in Step 1, like adding software, apply to every new computer that enrolls right away. You don't need a new image.


## Troubleshoot

**The package applies, but the Fleet osquery service doesn't exist**

Test the package on a running Windows computer with the `Install-ProvisioningPackage` PowerShell cmdlet, which writes logs you can read. This installs fleetd on that computer and enrolls it in Fleet, so use a test device:

```powershell
Install-ProvisioningPackage -PackagePath D:\fleet-zero-touch.ppkg -LogsDirectoryPath C:\ppkg-logs
```

**fleetd is running, but the host doesn't appear in Fleet**

Check that the device can reach your Fleet server, and that the MSI was built with the enroll secret for the fleet you expect. From another computer, `fleetctl debug connection https://fleet.example.com` tests the TLS connection fleetd uses.


## Further reading

- [Autopilot without Autopilot: zero-touch Windows deployment with Fleet](https://fleetdm.com/articles/autopilot-without-autopilot)
- [Enroll hosts](https://fleetdm.com/guides/enroll-hosts)
- [Windows MDM setup](https://fleetdm.com/guides/windows-mdm-setup)
- [Windows & Linux setup experience](https://fleetdm.com/guides/windows-linux-setup-experience)
- [Apply a provisioning package](https://learn.microsoft.com/en-us/windows/configuration/provisioning-packages/provisioning-apply-package) (Microsoft)
- [Provision Windows devices with Fleet, Okta, and a partner](https://fleetdm.com/guides/provision-windows-devices-with-fleet-okta-and-a-partner)
- [Provision PCs with apps](https://learn.microsoft.com/en-us/windows/configuration/provisioning-packages/provision-pcs-with-apps) (Microsoft)


<meta name="articleTitle" value="Windows zero touch without Entra or Autopilot">
<meta name="authorFullName" value="Luke Heath">
<meta name="authorGitHubUsername" value="lukeheath">
<meta name="publishedOn" value="2026-11-06">
<meta name="category" value="guides">
<meta name="description" value="Zero-touch Windows with Fleet can now sign end users in with your IdP and install software before their first sign-in. No Entra ID needed.">
