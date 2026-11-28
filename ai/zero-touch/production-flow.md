# Windows zero-touch setup with Fleet

The setup flow we're aiming for: a Windows device goes from the box to a configured, managed desktop with no IT hands on it, and without Microsoft Entra ID or Autopilot. Written for product and customers. The engineering detail is in [production-design.md](production-design.md) and [user-scoped-profiles.md](user-scoped-profiles.md), and the proof of concept in [logon-plugin-poc/](logon-plugin-poc/).

## In one paragraph

IT ships a Windows device with Fleet's agent (fleetd) on it. The end user turns it on and goes through the usual Windows setup pages, while the device quietly enrolls in Fleet. Setup ends at the Windows sign-in screen, which shows Fleet's sign-in page instead of a password box. The end user signs in there with their company identity provider (IdP). Fleet then knows who the device belongs to, and installs the fleet's settings, software and scripts while the device is still at the sign-in screen. When it's done, the end user chooses a Windows password and signs in to a ready desktop.

## What IT needs

- **Windows MDM turned on in Fleet.** No Entra ID or Autopilot.
- **An IdP connected for end user authentication** (SAML), as Fleet supports today.
- **Fleet's managed local admin account turned on.** Fleet creates this local admin account on each device and stores its password. Zero-touch needs it for two jobs:
  - **It keeps the device's MDM enrollment safe.** Windows ties a non-Entra MDM enrollment to one local account, and deleting that account's profile silently removes the device from MDM. After setup, Fleet moves the enrollment off the setup account to one Fleet controls, which isn't deleted when people come and go.
  - **It's IT's way into the device** if something goes wrong during setup.
- **A fleet with zero-touch turned on.** Its configuration profiles, software and scripts are what the device gets. With zero-touch on, devices receive nothing until an end user has signed in with the IdP.
- **fleetd on the device**, through either route:
  - **A factory image** from IT or a reseller.
  - **Imageless:** files copied to a new, unopened device, which Windows picks up on first boot.

## What the end user sees

1. **Turn on.** Windows starts its usual setup.
2. **Windows setup.** Region, keyboard, network if there's no cable. No Microsoft account page and no account creation.
3. **Sign in.** The sign-in screen shows Fleet's "Authentication required" page, then the company's IdP sign-in. There's no other way to sign in yet.
4. **Setting up.** "Setting up your device" lists the software and scripts as they install. Settings apply in the background.
5. **Choose a password.** "Welcome, Jane Doe. Choose a password for this computer." This creates their Windows account and signs them in.
6. **Desktop.** Software installed, settings applied, and Fleet Desktop in the taskbar showing everything as verified.

From then on the sign-in screen is normal Windows. If the device is reset, setup starts over.

## What IT sees in Fleet

| Stage | Host in Fleet |
|---|---|
| Device in Windows setup | Appears within minutes, with MDM on, waiting for the end user to sign in |
| End user signed in with the IdP | End user shown on the host; setup in progress; settings verifying |
| Setup done | Setup complete; settings verified; the end user's Windows account shown on the host |

## More than one user

Some settings are per user, such as user certificates or a user's Start menu. Every person who uses the device gets their own: the first end user and anyone who signs in later. Fleet applies each user's settings for that user only, and nothing already applied is removed or reinstalled when another user signs in.

## What's new in Fleet

Fleet already has Windows MDM, end user authentication with an IdP, setup experience software and scripts, and the managed local admin account. Zero-touch adds:
- the zero-touch setting on a fleet, which holds devices until the IdP sign-in;
- Fleet's sign-in page on the Windows sign-in screen, shipped with fleetd;
- tying the MDM enrollment to the managed local admin after setup;
- per-user settings for every user of the device;
- a way for IT past the sign-in screen during setup (design open).
