# Custom disk encryption profiles

_Available in Fleet Premium_

Fleet's built-in disk encryption enforcement covers the most common FileVault and BitLocker setups. If your organization needs settings Fleet doesn't manage directly, such as a specific FileVault deferral policy or a BitLocker encryption method, you can upload your own configuration profile instead.

Custom disk encryption profiles are allowed by default for macOS and Windows. To prevent conflicts, Fleet won't let a fleet use both a custom disk encryption profile and Fleet's disk encryption enforcement on the same platform.

## Prerequisites

- Fleet Premium.
- macOS or Windows MDM [turned on](https://fleetdm.com/guides/macos-mdm-setup).

## Turn on custom disk encryption profiles

Fleet checks for conflicts per platform and per fleet. A custom FileVault profile conflicts only with **Enable disk encryption (FileVault)**, and a custom BitLocker profile conflicts only with **Enable disk encryption (BitLocker) and escrow recovery key**.

- If [Fleet's disk encryption enforcement](https://fleetdm.com/guides/enforce-disk-encryption) is already on for a platform, Fleet rejects a new or edited custom disk encryption profile for that platform.
- If a fleet already has a custom disk encryption profile for a platform, Fleet won't turn on disk encryption enforcement for that platform.

This applies in the UI, the API, and GitOps. With GitOps, if a fleet's YAML turns on disk encryption enforcement and includes a custom disk encryption profile for the same platform, the run fails and Fleet applies none of the changes.

On macOS, you can turn on **Escrow recovery key** on its own and still use a custom FileVault profile. Fleet's escrow-only profile already includes an FDERecoveryKeyEscrow payload, so leave that payload out of your custom profile.

If a fleet had both enforcement and a custom disk encryption profile before you upgraded Fleet, both stay in place. The conflict errors appear the next time you edit the profile or change the disk encryption settings.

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

For the full upload workflow, including the API and GitOps, see [Configuration profiles](https://fleetdm.com/guides/custom-os-settings).

## Turn off custom disk encryption profiles

To block FileVault and BitLocker settings in custom configuration profiles on all fleets, set the `mdm.enable_custom_disk_encryption` server configuration option to `false`:

```yaml
mdm:
  enable_custom_disk_encryption: false
```

Or with the environment variable:

```
FLEET_MDM_ENABLE_CUSTOM_DISK_ENCRYPTION=false
```

This applies to both macOS and Windows. If you still set one of the deprecated options, `mdm.enable_custom_filevault` or `mdm.enable_custom_os_updates_and_filevault`, setting it to `false` also turns off custom disk encryption profiles. Only self-managed deployments can change this setting. If you're a Fleet managed cloud customer, contact Fleet to have it turned off for you.

See the [server configuration reference](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-enable-custom-disk-encryption) for more on applying server configuration changes.

## Troubleshoot

**"Couldn't add profile. Disk encryption is already enforced. Turn off disk encryption enforcement first."** Fleet's disk encryption enforcement is on for this profile's platform in the selected fleet. Turn off **Enable disk encryption** for that platform, or remove the FileVault or BitLocker settings from the profile.

**"Couldn't update disk encryption settings. A custom disk encryption profile already exists. Remove the custom profile first."** The fleet has a custom FileVault or BitLocker profile for the platform you're turning on enforcement for. Remove the custom profile, then turn on disk encryption.

**"Couldn't add. The configuration profile can't include FileVault settings."** The profile includes a FileVault payload, and `mdm.enable_custom_disk_encryption` is set to `false`. Set it to `true` or remove the setting, then try again.

**"Couldn't add. The configuration profile can't include BitLocker settings."** The profile targets a BitLocker CSP, and `mdm.enable_custom_disk_encryption` is set to `false`. Set it to `true` or remove the setting, then try again.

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
