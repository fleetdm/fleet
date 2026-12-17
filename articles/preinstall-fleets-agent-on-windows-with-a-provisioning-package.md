# Preinstall Fleet's agent on Windows with a provisioning package

When you ship a new Windows laptop straight to an end user, you want it enrolled in Fleet from the first boot, not after someone remembers to run an installer. A Windows provisioning package (`.ppkg`) handles this. You copy it to the device before its first boot. The first time the end user turns the device on, the package installs Fleet's agent (fleetd), so it's already running when they reach the desktop.

This guide is for devices that don't join Microsoft Entra ID during setup. If yours do, use [automatic enrollment or Windows Autopilot](https://fleetdm.com/guides/windows-mdm-setup#automatic-enrollment) instead, and Fleet installs fleetd for you.

## Prerequisites

- A Fleet server and the enroll secret for the fleet you want new devices to join. Find it on the **Hosts** page: select the fleet, then select **Add hosts**.
- Fleet Premium 5.1.0 or later, with [Windows MDM turned on](https://fleetdm.com/guides/windows-mdm-setup) and your IdP connected. Computers set up with the zero-touch guide always require end users to sign in with your IdP, whether or not end user authentication is turned on for the fleet. See the [Windows zero touch guide's prerequisites](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot#prerequisites).
- [`fleetctl`](https://fleetdm.com/guides/fleetctl#installing-fleetctl) installed. Building an MSI on macOS or Linux also requires [Docker](https://docs.docker.com/get-docker).
- A Windows 10 or 11 computer with [Windows Configuration Designer](https://www.microsoft.com/store/apps/9nblggh4tx22) installed from the Microsoft Store.
- A USB drive.
- Target devices running Windows 10 or 11 Pro or Enterprise, before their first boot.

> **Warning:** The fleetd MSI contains your enroll secret, and so does any package built from it. Encrypt the package (covered below), keep the USB drive with IT, and rotate the enroll secret if the package leaves your control.


## Set up devices with the zero-touch folder

<!-- TODO: Once `fleetctl package --zero-touch` writes this folder (Fleet 5.2.0), replace "Build fleetd", "Create the provisioning package", and "Export the package" with this section. The `.ppkg` vs MSI decision is still open. -->

Run the command in [Build fleetd](#build-fleetd). `fleetctl` writes a folder. Use `--outfile` to set the folder's name. The folder has these files:

- `fleet-zero-touch.ppkg`: a bundle with the fleetd MSI (including the sign-in components) and the WebView2 runtime.
- `Unattend.xml`: creates the temporary local account Windows requires to finish setup, and skips some setup pages. Each folder gets a random password for the account, and fleetd deletes the account once the sign-in screen appears.
- `easy-install.cmd`: copies the files where they need to go and powers off the device.


### Before you start

Working with a vendor? You don't need to follow these instructions. Learn more: TODO
If a vendor prepares your computers, give them the folder. They don't need the steps below.

Follow these steps before the device boots into Windows for the first time. Copy the folder onto a USB drive to insert into the computer.
Start the device in Windows PE (WinPE). Create a bootable drive by following Microsoft's [WinPE: Create USB bootable drive](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/winpe-create-usb-bootable-drive).

To skip more enrollment screens, edit `Unattend.xml`. Learn more in Microsoft's [OOBE settings](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/unattend/microsoft-windows-shell-setup-oobe).


### Easy mode

1. Find the drive letter of the USB drive that has the folder. [WinPE changes drive letters](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/winpe-identify-drive-letters) each time it starts.
2. Run `easy-install.cmd` to copy the files where they need to go and power off the device.

<!-- TODO: Add the exact command to run `easy-install.cmd`, and any parameters it takes. -->


### Manual mode

1. Find the drive letter of the drive that has the `Windows` folder. [WinPE changes drive letters](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/winpe-identify-drive-letters) each time it starts, so the Windows drive isn't always `C:`.
2. Copy `fleet-zero-touch.ppkg` to `\ProgramData\Microsoft\Provisioning\` on that drive.
3. Copy `Unattend.xml` to `\Windows\Panther\Unattend\` on that drive.
4. Shut down the device by running `wpeutil shutdown`, and send it to the end user.

> **Note:** Don't turn the device on again after you shut it down. The end user turns it on for the first time.


## Build fleetd

On the **Hosts** page, select the fleet, select **Add hosts**, then select the **Windows** tab. Leave **Type** set to **Workstation** and copy the command, then run it:

```bash
fleetctl package --type=msi --zero-touch --enable-scripts --fleet-desktop --fleet-url=https://fleet.example.com --enroll-secret=YOUR_ENROLL_SECRET
```

`fleetctl` writes the package to the current directory as `fleet-windows-amd64.msi`. If you're logged in to `fleetctl` and the enroll secret belongs to a fleet, the name includes the fleet's name, like `fleet-windows-amd64-workstations.msi`. To get the fixed name used below, add `--outfile=fleet-windows-amd64.msi` to the command. Copy the package to the Windows computer that runs Windows Configuration Designer, into an otherwise empty folder.

> **Note:** For Arm-based Windows devices, add `--arch=arm64` and build a separate package for them. Use `--outfile=fleet-windows-arm64.msi`, and use that name in **CommandFile** and **CommandLine** below.

> **Note:** Windows Configuration Designer imports every file in the folder that holds the installer. Extra files in that folder can break the build.

## Create the provisioning package

1. Open **Windows Configuration Designer** and select **Advanced provisioning**.
2. Enter a project name, such as "Fleet agent", and select **Next**.
3. Select **All Windows desktop editions** and select **Next**.
4. On **Import a provisioning package (optional)**, select **Finish**.
5. In **Available customizations**, go to **Runtime settings > ProvisioningCommands > PrimaryContext > Command**.
6. In **Name**, enter `fleetd` and select **Add**.
7. Select the new **fleetd** entry under **Command** and set:
   - **CommandFile**: select **Browse...** and choose `fleet-windows-amd64.msi`.
   - **CommandLine**: `msiexec.exe /i fleet-windows-amd64.msi /qn /norestart`
   - **ContinueInstall**: **TRUE**
   - **RestartRequired**: **FALSE**
   - **ReturnCodeRestart**: `3010`
   - **ReturnCodeSuccess**: `0`
8. Select **File > Save**, then select **OK** on the **Keep your info secure** message.

## Export the package

1. Select **Export > Provisioning package**.
2. Change **Owner** from **OEM** to **IT Admin** and select **Next**.
3. Select **Encrypt package** and enter a password in **Encryption password**. Save it somewhere secure, since you'll type it on every device. Select **Next**.
4. Choose where to save the package and select **Next**. By default, it's saved in the project folder.
5. Select **Build**. When you see **All done!**, select **Finish**.
6. Keep the `.ppkg` file where you can reach it. You copy it to each device in the next section.

> **Note:** Only the `.ppkg` file is encrypted. The MSI stays in the folder you copied it to, and the project folder records its path. Delete the MSI and the project folder after you build, or store them somewhere secure.

## Apply the package and ship the device

Windows reads `Unattend.xml` before the first setup screen, so copy the package and an `Unattend.xml` file to each device before anyone turns Windows on, instead of applying the package at the setup screen.

1. If you haven't already, [create an `Unattend.xml` file](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot#step-3-create-an-unattend-xml-file).
2. For each new device, follow [Step 4 of the Windows zero touch guide](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot#step-4-put-the-files-on-the-computers) to copy both files with Windows PE (WinPE) and shut the device down.

After the device is powered off, do not turn it back on yourself. The device is ready to ship. When the end user powers it on, they sign in with your identity provider (IdP), and Fleet sets up the device before they reach the desktop. Learn more in the [Windows zero touch guide](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot).

> **Note:** The device enrolls on its own. As soon as the end user connects it to Wi-Fi, fleetd checks in and completes enrollment, and anything you've set to install or configure automatically starts then.

> **Note:** Windows MDM [turns on after an end user signs in](https://fleetdm.com/guides/windows-mdm-setup#manual-enrollment). Until then, the host reports MDM as "Off", and configuration profiles stay queued.

## Troubleshoot

**The package applies, but the Fleet osquery service doesn't exist**

Test the package on a running Windows computer with the `Install-ProvisioningPackage` PowerShell cmdlet, which writes logs you can read. This installs fleetd on that computer and enrolls it in Fleet, so use a test device:

```powershell
Install-ProvisioningPackage -PackagePath D:\fleet-agent.ppkg -LogsDirectoryPath C:\ppkg-logs
```

The most common cause is a **CommandLine** that doesn't match the MSI's file name. The command runs from the folder where Windows extracts the package, so use the file name alone, not a full path.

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
