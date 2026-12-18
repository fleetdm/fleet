# Windows zero touch without Entra or Autopilot

Zero touch with Fleet signs the end user in with your identity provider (IdP) and installs their software before they reach the Windows desktop. It doesn't use Windows Autopilot, so it doesn't need Microsoft Entra ID. Watch a [preview](https://www.youtube.com/watch?v=dhcDhM1-Vbg) of what end users see.

You generate a folder with `fleetctl` that has a [provisioning package](https://fleetdm.com/guides/preinstall-fleets-agent-on-windows-with-a-provisioning-package) and an `Unattend.xml` file, and copy its files to each computer, or a partner does it for you. You can also capture a prepared computer as an image to keep deploying it, or give the image to your OEM to flash computers quickly. A Fleet factory image is [coming soon](https://github.com/fleetdm/fleet/issues/57617).

<div purpose="embedded-content">
   <iframe src="https://www.youtube.com/embed/QJNpKB2yNmE" allowfullscreen></iframe>
</div>


## What's new

Before Fleet 5.1.0, a provisioning package only installed Fleet's agent (fleetd). The end user created their own Windows account during setup, and software installed after they signed in. Now the package also signs the end user in with your IdP and installs their software before they reach the desktop.


## Still no Entra ID

Zero touch with Fleet doesn't use Windows Autopilot, so it doesn't need Microsoft Entra ID.

With Fleet, the computer arrives with fleetd already on it, so it knows where to enroll. Your IdP confirms who the end user is, whether that's Okta, Google Workspace, Microsoft Entra ID, or another IdP Fleet supports.


## Prerequisites

- Fleet Premium 5.1.0 or later, with [Windows MDM turned on](https://fleetdm.com/guides/windows-mdm-setup).
- Your IdP connected in **Settings > Integrations > Authentication (SSO) > End users**. If you haven't connected an IdP, end users see an error during setup.
- Windows 10 or 11.
- Everything in the provisioning package guide's [prerequisites](https://fleetdm.com/guides/preinstall-fleets-agent-on-windows-with-a-provisioning-package#prerequisites).

> **Note:** Make sure computers aren't registered in Windows Autopilot, including by your OEM at purchase, because Windows can start the Autopilot sign-in instead of Fleet's setup after a wipe. This can also be prevented by using **Actions > Reset** instead, which wipes the host and keeps the zero-touch files in place.


## Step 1: Set up the fleet for new computers

Choose the fleet new computers should join, then set up what happens on first boot.

1. Select the fleet from the fleet dropdown.
2. Optional: go to **Controls > Setup experience > Users** and, under **End user authentication**, check **Require IdP authentication**.
   > **Note:** Computers set up with this guide always require end users to sign in with your IdP, whether or not **Require IdP authentication** is checked.
3. Go to **Controls > Setup experience > Install software**, select the **Windows** tab, and add the software every end user should have on day one.
4. Optional: go to **Controls > OS settings > Disk encryption** and turn on disk encryption. Fleet turns on BitLocker during setup and stores the recovery key.

Learn more in the [Windows and Linux setup experience guide](https://fleetdm.com/guides/windows-linux-setup-experience).


## Step 2: Build the zero-touch folder

Follow the provisioning package guide's [Build the zero-touch package](https://fleetdm.com/guides/preinstall-fleets-agent-on-windows-with-a-provisioning-package#build-the-zero-touch-package).


## Step 3: Put the files on the computers

If your OEM or partner prepares the computers, give them the folder.

Windows reads `Unattend.xml` before the first setup screen, so copy the files to each computer before anyone turns Windows on for the first time. Follow the provisioning package guide's [Copy the files to the device](https://fleetdm.com/guides/preinstall-fleets-agent-on-windows-with-a-provisioning-package#copy-the-files-to-the-device).

> **Note:** Don't turn the computer on again after you shut it down. The end user turns it on for the first time.


## Optional: Make an image

After you place the files on a computer, you can capture it as an image to keep deploying the same setup. Your OEM can also load the image at the factory to flash computers quickly. Changes you make to the fleet in Step 1, like adding software, apply to every new computer that enrolls right away. You don't need a new image.


## What end users see

1. They turn on the computer and connect to Wi-Fi.
2. Windows shows **Setting up your device** and Fleet's **Authentication required** page. They select **Sign in**, which opens your IdP's sign-in page.
3. They sign in with their work account.
4. Fleet installs their software and shows progress on screen.
5. They choose a password for their new Windows account. Windows signs them in.

> **Note:** A Windows password that matches the end user's IdP password is [coming soon](https://github.com/fleetdm/fleet/issues/57799).

Setup takes a few minutes, depending on how much software you add.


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
