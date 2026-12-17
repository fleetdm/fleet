# Preinstall Fleet's agent on Windows with a provisioning package

When you ship a new Windows laptop straight to an end user, you want it enrolled in Fleet from the first boot, not after someone remembers to run an installer. A Windows provisioning package (`.ppkg`) handles this. `fleetctl` generates the package and the other files you need. You copy them to the device before its first boot. The first time the end user turns the device on, the package installs Fleet's agent (fleetd), so it's already running when they reach the desktop.

This guide is for devices that don't join Microsoft Entra ID during setup. If yours do, use [automatic enrollment or Windows Autopilot](https://fleetdm.com/guides/windows-mdm-setup#automatic-enrollment) instead, and Fleet installs fleetd for you.


## Prerequisites

- A Fleet server and the enroll secret for the fleet you want new devices to join. Find it on the **Hosts** page: select the fleet, then select **Add hosts**.
- Fleet Premium 5.1.0 or later, with [Windows MDM turned on](https://fleetdm.com/guides/windows-mdm-setup) and your IdP connected. Computers set up with the zero-touch guide always require end users to sign in with your IdP, whether or not end user authentication is turned on for the fleet. See the [Windows zero touch guide's prerequisites](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot#prerequisites).
- [`fleetctl`](https://fleetdm.com/guides/fleetctl#installing-fleetctl) 5.2.0 or later installed. Building the package on macOS or Linux also requires [Docker](https://docs.docker.com/get-docker).
- A USB drive.
- Target devices running Windows, before their first boot.

> **Warning:** The package in the folder contains your enroll secret. Keep the folder and the USB drive with IT, and rotate the enroll secret if the folder leaves your control.


## Build the zero-touch package

On the **Hosts** page, select the fleet, select **Add hosts**, then select the **Windows** tab. Leave **Type** set to **Workstation** and copy the command, add `--zero-touch` then run it. Here's an example:

```bash
fleetctl package --type=msi --zero-touch --enable-scripts --fleet-desktop --fleet-url=https://fleet.example.com --enroll-secret=YOUR_ENROLL_SECRET
```

`fleetctl` writes a folder to the current directory. It's named like the MSI would be, without `.msi`, for example `fleet-windows-amd64`. If you're logged in to `fleetctl` and the enroll secret belongs to a fleet, the name includes the fleet's name, like `fleet-windows-amd64-workstations`. To choose the name, add `--outfile=<folder name>` to the command.

> **Note:** For Arm-based Windows devices, add `--arch=arm64` and build a separate folder for them.

The folder has these files:

- `fleet-zero-touch.ppkg`: a bundle with the zero-touch fleetd MSI.
- `Unattend.xml`: creates a temporary local account that zero-touch requires, and skips some setup pages.
> **Note:** Keep the `_fleetsetup` account and don't change its password. Early in setup, fleetd replaces the placeholder password with a random one, and it deletes the account automatically when setup ends.
- `easy-install.cmd`: copies the files where they need to go and powers off the device.


## Copy the files to the device


### Before you start

If a vendor prepares your computers, give them the folder. They don't need to follow these steps.

To set which enrollment screens are skipped, edit `Unattend.xml`. Learn more in Microsoft's [OOBE settings](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/unattend/microsoft-windows-shell-setup-oobe).

> **Note:** Don't hide the Join Wireless Network page (`HideWirelessSetupInOOBE`) unless the computers connect with Ethernet. End users need a network connection to sign in.

Follow these steps before the device boots into Windows for the first time.


### Boot into WinPE


1. Create a bootable Windows PE (WinPE) drive by following Microsoft's [WinPE: Create USB bootable drive](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/winpe-create-usb-bootable-drive).
2. Copy the zero-touch folder onto that drive.
3. Boot to WinPE.
4. Find the drive letter of the USB drive that has the folder. [WinPE changes drive letters](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/winpe-identify-drive-letters) each time it starts.


### Easy mode

1. Switch to the drive that has the folder, and open the folder. For example, if the drive is `D:` and the folder is `fleet-windows-amd64`, run:

```
D:
cd fleet-windows-amd64
```

2. Run `easy-install.cmd` to copy the files where they need to go and power off the device.


### Manual mode

1. Find the drive letter of the drive that has the `Windows` folder. [WinPE changes drive letters](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/winpe-identify-drive-letters) each time it starts, so the Windows drive isn't always `C:`. Use this in place of `%WINDIR%` below.
2. Copy `fleet-zero-touch.ppkg` to `%WINDIR%\ProgramData\Microsoft\Provisioning\` on that drive.
3. Copy `Unattend.xml` to `%WINDIR%\Windows\Panther\Unattend\` on that drive.
4. Shut down the device by running `wpeutil shutdown`.


## Ship the device

After the device is powered off, don't turn it back on yourself. The device is ready to ship. When the end user powers it on, they sign in with your identity provider (IdP), and Fleet sets up the device before they reach the desktop. Learn more in the [Windows zero touch guide](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot).

> **Note:** The device enrolls on its own. As soon as the end user connects it to Wi-Fi, fleetd checks in and completes enrollment, and anything you've set to install or configure automatically starts then.

> **Note:** Windows MDM [turns on after an end user signs in](https://fleetdm.com/guides/windows-mdm-setup#manual-enrollment). Until then, the host reports MDM as "Off", and configuration profiles stay queued.


## Troubleshoot

**The package applies, but the Fleet osquery service doesn't exist**

Test the package on a running Windows computer with the `Install-ProvisioningPackage` PowerShell cmdlet, which writes logs you can read. This installs fleetd on that computer and enrolls it in Fleet, so use a test device:

```powershell
Install-ProvisioningPackage -PackagePath D:\fleet-zero-touch.ppkg -LogsDirectoryPath C:\ppkg-logs
```

**fleetd is running, but the host doesn't appear in Fleet**

Check that the device can reach your Fleet server, and that the MSI was built with the enroll secret for the fleet you expect. From another computer, `fleetctl debug connection https://fleet.example.com` tests the TLS connection fleetd uses.


## Further reading

- [Enroll hosts](https://fleetdm.com/guides/enroll-hosts)
- [Windows MDM setup](https://fleetdm.com/guides/windows-mdm-setup)
- [Windows & Linux setup experience](https://fleetdm.com/guides/windows-linux-setup-experience)
- [Apply a provisioning package](https://learn.microsoft.com/en-us/windows/configuration/provisioning-packages/provisioning-apply-package) (Microsoft)
- [Provision PCs with apps](https://learn.microsoft.com/en-us/windows/configuration/provisioning-packages/provision-pcs-with-apps) (Microsoft)

<meta name="articleTitle" value="Preinstall Fleet's agent on Windows with a provisioning package">
<meta name="authorFullName" value="Allen Houchins">
<meta name="authorGitHubUsername" value="allenhouchins">
<meta name="publishedOn" value="2026-09-23">
<meta name="category" value="guides">
<meta name="description" value="Build a Windows provisioning package that installs Fleet's agent during setup, so devices ship to end users already enrolled in Fleet.">
