# Enforce BitLocker encryption type with a custom profile

BitLocker can encrypt a Windows drive in two ways: used space only, or the full disk. If you don't set the type, Windows picks for you or asks the user. This guide explains when to use each type and shows how to enforce one with a custom BitLocker profile in Fleet. It builds on [Custom disk encryption profiles](https://fleetdm.com/guides/custom-disk-encryption-profiles), which covers turning the feature on.

This guide covers encryption type for the OS (C:) drive only, since that's the drive Fleet encrypts and escrows recovery keys for. For other BitLocker settings, such as encryption method or startup authentication, see Microsoft's [BitLocker CSP](https://learn.microsoft.com/windows/client-management/mdm/bitlocker-csp) reference.

## Used space only vs. full disk

| | Used space only | Full disk |
|---|---|---|
| What gets encrypted | Only the blocks that currently hold data. New data is encrypted as it's written. | Every block on the drive, including free space. |
| Time to encrypt | Fast, often minutes. | Slower, scales with drive size. |
| Deleted data from before encryption | Can still be recovered from free space. | Encrypted along with everything else. |
| Best fit | New or freshly imaged computers that have never held sensitive data. | Computers that were in use before encryption, or reassigned from another person. |

**Use used space only** when you're rolling out to new hardware or reimaging. Free space on a new drive holds nothing worth protecting, so encrypting it only adds time before the host reports as encrypted.

**Use full disk** when a computer was in use before you turned on BitLocker. Files deleted before encryption can stay in free space, and used space only encryption leaves those blocks readable to anyone with the physical drive.

> **Note:** If you can't be sure of a computer's history, choose full disk. It's slower once, but it leaves no gap.

## Prerequisites

- Fleet Premium.
- Windows MDM turned on in Fleet.
- Custom disk encryption profiles turned on (`mdm.enable_custom_disk_encryption`). See [Custom disk encryption profiles](https://fleetdm.com/guides/custom-disk-encryption-profiles).
- Hosts running Windows 11, or Windows 10 version 2004 or later with KB5005101. Older builds don't support the encryption type settings.
- Hosts that aren't encrypted yet. Windows reads the encryption type only when BitLocker turns on, so changing it on an encrypted drive does nothing. To switch an encrypted host to a different type, decrypt the drive first.

## Step 1: Create the profile

Save the following as `bitlocker-full-disk-encryption.xml`. This profile silently turns on BitLocker for the OS drive, lets standard users trigger encryption, and sets the encryption type to full disk. Keep all these settings in one profile, because Microsoft requires BitLocker settings to arrive together in a single SyncML payload.

```xml
<Replace>
  <CmdID>1</CmdID>
  <Item>
    <Meta>
      <Format xmlns="syncml:metinf">int</Format>
    </Meta>
    <Target>
      <LocURI>./Device/Vendor/MSFT/BitLocker/RequireDeviceEncryption</LocURI>
    </Target>
    <Data>1</Data>
  </Item>
</Replace>
<Replace>
  <CmdID>2</CmdID>
  <Item>
    <Meta>
      <Format xmlns="syncml:metinf">int</Format>
    </Meta>
    <Target>
      <LocURI>./Device/Vendor/MSFT/BitLocker/AllowWarningForOtherDiskEncryption</LocURI>
    </Target>
    <Data>0</Data>
  </Item>
</Replace>
<Replace>
  <CmdID>3</CmdID>
  <Item>
    <Meta>
      <Format xmlns="syncml:metinf">int</Format>
    </Meta>
    <Target>
      <LocURI>./Device/Vendor/MSFT/BitLocker/AllowStandardUserEncryption</LocURI>
    </Target>
    <Data>1</Data>
  </Item>
</Replace>
<Replace>
  <CmdID>4</CmdID>
  <Item>
    <Meta>
      <Format xmlns="syncml:metinf">chr</Format>
    </Meta>
    <Target>
      <LocURI>./Device/Vendor/MSFT/BitLocker/SystemDrivesEncryptionType</LocURI>
    </Target>
    <Data>&lt;enabled/&gt;&lt;data id="OSEncryptionTypeDropDown_Name" value="1"/&gt;</Data>
  </Item>
</Replace>
```

The encryption type lives in `SystemDrivesEncryptionType`, which sets the type for the OS drive. It takes one of three values: `0` lets the user choose, `1` is full disk, and `2` is used space only.

To enforce used space only instead, change `value="1"` to `value="2"` and save the file as `bitlocker-used-space-only-encryption.xml`:

```xml
<Data>&lt;enabled/&gt;&lt;data id="OSEncryptionTypeDropDown_Name" value="2"/&gt;</Data>
```

<!-- TODO (Deelan): Microsoft's CSP docs say silent encryption through RequireDeviceEncryption only supports full disk. Confirm what the used space only profile did on your VM. If it fell back to full disk, replace this comment with a Warning callout saying so. If it worked, delete this comment. -->

## Step 2: Upload the profile to Fleet

1. In Fleet, go to **Controls** > **OS settings** > **Configuration profiles**.
2. Select the fleet you want to target.
3. Select **Add profile**, then **Create manually**, and choose your XML file.

<!-- TODO (Deelan): Screenshot of the profile listed under Configuration profiles. -->

> **Warning:** If Fleet's built-in disk encryption enforcement is also on for this fleet, the two can conflict. Test on a fleet with built-in enforcement turned off before rolling out more widely.

<!-- TODO (Deelan): Confirm whether built-in enforcement was on or off during your test and adjust the warning above if needed. -->

## Verify the encryption type

Once the profile is delivered and BitLocker has started, check the result on a host:

1. Open PowerShell as an administrator.
2. Run `manage-bde -status C:`.
3. Check **Conversion Status**. It reads `Used Space Only Encrypted` for used space only, and `Fully Encrypted` for full disk.

<!-- TODO (Deelan): manage-bde output for each type, and how long encryption took with the disk size. -->

To confirm the policy itself landed, check the registry value `OSEncryptionType` under `HKLM\SOFTWARE\Policies\Microsoft\FVE`. It should be `1` for full disk or `2` for used space only.

## Troubleshoot

**Upload fails with an error about BitLocker settings.** Custom disk encryption profiles aren't turned on. Set `mdm.enable_custom_disk_encryption` to `true` and upload again.

**Host shows the wrong encryption type.** The drive was probably encrypted before the profile arrived. Decrypt the drive and let the profile turn BitLocker on again.

## Further reading

- [Custom disk encryption profiles](https://fleetdm.com/guides/custom-disk-encryption-profiles)
- [BitLocker CSP](https://learn.microsoft.com/windows/client-management/mdm/bitlocker-csp)
- [Enable-BitLocker](https://learn.microsoft.com/en-us/powershell/module/bitlocker/enable-bitlocker)

<meta name="articleTitle" value="Enforce BitLocker encryption type with a custom profile">
<meta name="authorFullName" value="Deelan">
<meta name="authorGitHubUsername" value="d-sabido">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-12-11">
<meta name="description" value="Learn when to use used space only or full disk BitLocker encryption, and how to enforce each with a custom profile in Fleet.">
