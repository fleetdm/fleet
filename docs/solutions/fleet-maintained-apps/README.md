# Configuration profiles for Fleet-maintained apps

Some macOS [Fleet-maintained apps](https://fleetdm.com/software-catalog) ship a system extension. macOS blocks the extension until the end user approves it in System Settings, unless a configuration profile allows it. Each profile in this folder allows the system extensions of one app. You can also download it from the app's page in the software catalog.

## Deploy a profile

1. In Fleet, go to **Controls > OS settings > Configuration profiles**.
2. Select the fleet you install the app on.
3. Add the profile before you install the app.

Things to know:

- The profile only works when it's delivered by MDM. Opening it on a Mac won't install it.
- It only allows the extension to load. macOS might still ask the end user for other permissions, such as adding a VPN configuration, filtering network content, or full disk access.
- Removing the profile deactivates the extension.

## Add or update a profile

The macOS validator in [cmd/maintained-apps/validate](../../../cmd/maintained-apps/validate) installs each changed app in CI and compares its system extensions with the profile here. If they don't match, the check fails and the job log includes the profile to copy into this folder.

- Name the file `<app>-system-extensions.mobileconfig`, where `<app>` is the app's slug without `/darwin`. The website and the validator use this name to find the profile.
- Don't edit a profile by hand. Its identifiers come from the app's slug, so a new version replaces the one that's already deployed.
- Extension types aren't listed for a vendor that ships a camera extension. Apple's payload has no type for them, and listing other types would block the camera extension.
