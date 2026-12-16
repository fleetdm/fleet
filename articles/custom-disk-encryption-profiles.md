# Custom disk encryption profiles

_Available in Fleet Premium_

Fleet's built-in disk encryption enforcement covers the most common FileVault and BitLocker setups. If your organization needs settings Fleet doesn't manage directly, such as a specific FileVault deferral policy or a BitLocker encryption method, you can upload your own configuration profile instead.

Custom disk encryption profiles are always allowed in Fleet Premium for macOS and Windows. To prevent conflicts, Fleet won't let a fleet use both a custom disk encryption profile and Fleet's disk encryption enforcement on the same platform, with a few exceptions listed under [Profiles that work alongside Fleet's enforcement](#profiles-that-work-alongside-fleets-enforcement).

## Prerequisites

- Fleet Premium.
- macOS or Windows MDM [turned on](https://fleetdm.com/guides/macos-mdm-setup).

## Conflicts with Fleet's disk encryption enforcement

Fleet checks for conflicts per platform and per fleet. A custom FileVault profile conflicts only with **Enable disk encryption (FileVault)**, and a custom BitLocker profile conflicts only with **Enable disk encryption (BitLocker) and escrow recovery key**.

- If [Fleet's disk encryption enforcement](https://fleetdm.com/guides/enforce-disk-encryption) is already on for a platform, Fleet rejects a new or edited custom disk encryption profile for that platform.
- If a fleet already has a custom disk encryption profile for a platform, Fleet won't turn on disk encryption enforcement for that platform.

This applies in the UI, the API, and GitOps. With GitOps, if a fleet's YAML turns on disk encryption enforcement and includes a custom disk encryption profile for the same platform, the run fails and Fleet applies none of the changes.

### Switch with GitOps

With GitOps, switching between a custom disk encryption profile and Fleet's disk encryption takes two steps:

1. Remove the one you're replacing from the fleet's YAML (the custom profile, or the disk encryption setting) and run `fleetctl gitops`.
2. Add the other one and run `fleetctl gitops` again.

If you make both changes at once, the run fails, and `fleetctl gitops --dry-run` reports the conflict.

On macOS, you can turn on **Escrow recovery key** on its own and still use a custom FileVault profile. Fleet's escrow-only profile already includes an FDERecoveryKeyEscrow payload, so leave that payload out of your custom profile.

### Profiles that work alongside Fleet's enforcement

These profiles don't conflict with Fleet's disk encryption enforcement, so you can use them while it's on.

**macOS:** A profile whose only FileVault setting is `dontAllowFDEDisable` in a `com.apple.MCX` payload, like the one Fleet's [CIS policies](https://fleetdm.com/guides/cis-benchmarks) recommend. Fleet's own FileVault profile sets the same key.

**Windows:** A profile that only targets these [BitLocker CSP](https://learn.microsoft.com/en-us/windows/client-management/mdm/bitlocker-csp) settings for removable and fixed data drives:

- `RemovableDrivesRequireEncryption`
- `RemovableDrivesConfigureBDE`
- `RemovableDrivesEncryptionType`
- `RemovableDrivesExcludedFromEncryption`
- `FixedDrivesRequireEncryption`
- `FixedDrivesRecoveryOptions`
- `FixedDrivesEncryptionType`

Fleet only escrows BitLocker recovery keys when it enforces disk encryption. These settings let you encrypt other drives while keeping Fleet's enforcement and key escrow for the OS drive. A profile that includes any other BitLocker setting, alongside these or on its own, conflicts.

The BitLocker startup PIN isn't an exception. A custom profile that sets it conflicts with Fleet's enforcement. To require a PIN, check **Require BitLocker PIN** in Fleet's disk encryption settings instead. See [Enforce disk encryption](https://fleetdm.com/guides/enforce-disk-encryption).

### Upgrading from an earlier version

If a fleet had both enforcement and a custom disk encryption profile before you upgraded Fleet, both stay in place. The conflict errors appear the next time you edit the profile or change the disk encryption settings.

> **Warning:** Custom disk encryption configuration profiles can conflict with the profiles Fleet manages when [Fleet's disk encryption enforcement](https://fleetdm.com/guides/enforce-disk-encryption) is also turned on for the same hosts. Test your profile on a fleet with Fleet's disk encryption enforcement turned off before rolling it out more broadly.

## Upload a custom FileVault profile

You can upload a `.mobileconfig` profile that configures FileVault directly, including [FDEFileVault](https://developer.apple.com/documentation/devicemanagement/fdefilevault), [FDEFileVaultOptions](https://developer.apple.com/documentation/devicemanagement/fdefilevaultoptions), and [FDERecoveryKeyEscrow](https://developer.apple.com/documentation/devicemanagement/fderecoverykeyescrow) payloads.

1. In the Fleet UI, head to **Controls > OS settings > Configuration profiles**.
2. Select the fleet you want to add the profile to.
3. Select **Add profile**, select **Create manually**, and choose your `.mobileconfig` file.

For the full upload workflow, including the API and GitOps, see [Configuration profiles](https://fleetdm.com/guides/custom-os-settings).

## Upload a custom BitLocker profile

You can upload a Windows configuration profile that targets any [BitLocker CSP](https://learn.microsoft.com/en-us/windows/client-management/mdm/bitlocker-csp), for example `./Device/Vendor/MSFT/BitLocker/AllowStandardUserEncryption`.

1. In the Fleet UI, head to **Controls > OS settings > Configuration profiles**.

2. Select the fleet you want to add the profile to.
3. Select **Add profile**, select **Create manually**, and choose your Windows configuration profile XML file.

To enforce used space only or full disk encryption, see [Enforce BitLocker encryption type with a custom profile](https://fleetdm.com/guides/enforce-bitlocker-encryption-type).

For the full upload workflow, including the API and GitOps, see [Configuration profiles](https://fleetdm.com/guides/custom-os-settings).

## Server configuration

The `mdm.enable_custom_disk_encryption` server configuration option and its deprecated aliases, `mdm.enable_custom_filevault` and `mdm.enable_custom_os_updates_and_filevault`, no longer have any effect. Fleet still accepts them, so servers that set them keep starting. You can remove them from your configuration.

## Troubleshoot

**"Couldn't add profile. Disk encryption is already enforced. Turn off disk encryption enforcement first."** Fleet's disk encryption enforcement is on for this profile's platform in the selected fleet. Turn off **Enable disk encryption** for that platform, or remove the FileVault or BitLocker settings from the profile.

**"Couldn't update disk encryption settings. A custom disk encryption profile already exists. Remove the custom profile first."** The fleet has a custom FileVault or BitLocker profile for the platform you're turning on enforcement for. Remove the custom profile, then turn on disk encryption.

## Further reading

- [Enforce disk encryption](https://fleetdm.com/guides/enforce-disk-encryption)
- [Configuration profiles](https://fleetdm.com/guides/custom-os-settings)
- [Server configuration reference](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-enable-custom-disk-encryption)

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="authorFullName" value="Kitzy">
<meta name="publishedOn" value="2026-08-29">
<meta name="articleTitle" value="Custom disk encryption profiles">
<meta name="description" value="Upload your own FileVault or BitLocker configuration profile instead of Fleet's built-in disk encryption enforcement.">
