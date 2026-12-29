# Enter the BIOS on Dell, HP, Lenovo, and other PCs

PC manufacturers use different keys for getting into the BIOS, and the window for pressing them can last only a second or two. This guide lists the keys for common business PCs, and shows you how to restart a PC straight into the BIOS from Windows or Linux, without needing to mash a key.

Modern PCs use UEFI firmware, but most people and many manufacturers still call it the BIOS, so we'll use that terminology throughout the guide.

> **Note:** If you want to change the same setting on many PCs, you may not need to open the BIOS at all. Fleet can change BIOS settings with a script on [Dell](https://fleetdm.com/guides/manage-dell-pcs-with-fleet), [HP](https://fleetdm.com/guides/manage-hp-pcs-with-fleet), and [Lenovo](https://fleetdm.com/guides/manage-lenovo-pcs-with-fleet) PCs.

## Prerequisites

- Physical access to the PC, or someone who has it.
- The BIOS password, if your organization set one.
- The BitLocker recovery key, if the PC runs Windows with BitLocker turned on. In Fleet, open the **Host details** page and select **Actions > Show disk encryption key**.

> **Warning:** Some BIOS changes, such as turning off the TPM, make BitLocker ask for the recovery key at the next startup. Confirm you have the key before you change anything.

## Find the key for your PC

| Manufacturer | Open the BIOS | Open the one-time boot menu |
|:---|:---|:---|
| Dell | `F2` | `F12` |
| HP | `F10`, or `Esc` then `F10` | `Esc` then `F9` |
| Lenovo ThinkPad, ThinkCentre, and ThinkStation | `F1` | `F12` |
| Lenovo ThinkBook | `F1` or `F2`, depending on the model | `F12` |
| Lenovo IdeaPad | `F2` | `F12`, or Novo button, then **Boot Menu** |
| Microsoft Surface | Volume up + power | Volume down + power (starts from USB) |
| ASUS | `F2`, or `Del` on some older desktops | `Esc` on laptops and all-in-ones |
| Acer | `F2` on laptops, `Del` on desktops | `F12`, if turned on in the BIOS |
| Framework | `F2` | `F12` |

Keys can vary by model. If yours doesn't work, check the manufacturer's manual or restart into the BIOS from the operating system instead. If you need to boot from a USB drive, use the one-time boot menu key, rather than changing the boot order.

To look up a PC's manufacturer and model in Fleet, go to **Reports**, select **Add report**, and run this query:

```sql
SELECT hardware_vendor, hardware_model, hardware_version FROM system_info;
```

## Open the BIOS with a key

1. Save your work and shut down the PC. On Windows, hold `Shift` while you select **Shut down** so that Windows shuts down fully.
2. Turn on the PC.
3. Tap the BIOS key about once per second, starting as soon as the screen lights up.
4. Stop when the BIOS opens. If the operating system starts instead, shut down and try again.

Some manufacturers need something different:

### HP

On desktops such as the Elite Mini, hold `F10` before you turn on the PC, and keep holding it until the BIOS opens. On laptops, press `F10` when the HP logo appears. If that doesn't work, tap `Esc` as soon as the PC turns on, then press `F10`.

### Lenovo

If the function keys control volume and brightness, hold `Fn` as well, for example `Fn` + `F1`.

Some IdeaPad and ThinkBook laptops have a Novo button, which can be a small pinhole on the side or bottom of the laptop. With the laptop off, press it with a straightened paper clip or a SIM ejector tool. Then choose the BIOS setup or the boot menu.

### Microsoft Surface

1. Shut down the Surface and wait about 10 seconds.
2. Hold the volume up button, then press and release the power button.
3. Keep holding volume up until the UEFI screen appears.

These steps work on Surface Pro 4 and later, and on all Surface Laptop, Surface Book, Surface Go, and Surface Studio models.

### ASUS

With the PC off, hold `F2`, then press the power button. Release `F2` when the BIOS opens.

### Dell tablets

Hold the volume up button, then press and release the power button. Keep holding volume up until the boot menu appears, then select **BIOS Setup**.

## Open the BIOS from Windows

This works on UEFI PCs from any manufacturer, as long as Windows starts.

1. Go to **Settings > System > Recovery**. On Windows 10, go to **Settings > Update & Security > Recovery**.
2. Next to **Advanced startup**, select **Restart now**.
3. Select **Troubleshoot > Advanced options > UEFI Firmware Settings**.
4. Select **Restart**.

Or, run this command in a terminal as an administrator:

```powershell
shutdown /r /fw /t 0
```

## Open the BIOS from Linux

On a UEFI PC that uses systemd, run:

```sh
sudo systemctl reboot --firmware-setup
```

## Suspend BitLocker before you change settings

Skip this if you only want to look at the BIOS. Suspending BitLocker keeps Windows from asking for the recovery key after a planned change to the TPM, Secure Boot, or firmware.

1. In Windows, open PowerShell as an administrator and run this command right before you restart:

   ```powershell
   Suspend-BitLocker -MountPoint "C:" -RebootCount 1
   ```

2. Restart into the BIOS, make your change, then save and exit.
3. After Windows starts, open PowerShell as an administrator and check that `Protection Status` is on:

   ```powershell
   manage-bde -status C:
   ```

If protection is still off, run `Resume-BitLocker -MountPoint "C:"`.

> **Note:** Where you enforce disk encryption, Fleet [turns BitLocker protection back on](https://fleetdm.com/guides/enforce-disk-encryption#bitlocker-protection-windows) when it finds it off. If you suspend BitLocker long before the restart, Fleet may resume it first.

## Troubleshooting

**The PC starts Windows before you can press the key**

Fast startup or a fast boot setting can shorten the window. [Restart into the BIOS from Windows](#open-the-bios-from-windows) instead.

**The key does nothing**

Try holding `Fn` with the key. If you use a wireless or docked keyboard, connect a wired USB keyboard to the PC, or use the laptop's own keyboard.

**"UEFI Firmware Settings" is missing in Windows**

The PC may be starting in legacy BIOS mode. Press `Windows` + `R`, run `msinfo32`, and check **BIOS Mode**. If it says **Legacy**, use the manufacturer's key.

**The boot menu key does nothing on an Acer PC**

Open the BIOS and turn on **F12 Boot Menu**. Some Acer laptops don't have this setting.

**The BIOS asks for a password you don't have**

Check with whoever set up the PC. If nobody has the password, contact the manufacturer. Fleet can't recover a BIOS password.

**Windows asks for a BitLocker recovery key after you exit**

In Fleet, open the **Host details** page and select **Actions > Show disk encryption key**. If nobody changed a BIOS setting, find out why the prompt appeared before you unlock the PC.

## Further reading

- [Dell: enter BIOS or UEFI setup](https://www.dell.com/support/kbdoc/en-us/000126121/access-uefi-bios-system-setup-from-windows-on-your-dell-system)
- [HP: BIOS setup on business laptops and desktops (PDF)](https://h10032.www1.hp.com/ctg/Manual/c04685655.pdf)
- [Lenovo: enter BIOS on ThinkPad, ThinkCentre, and ThinkStation](https://support.lenovo.com/us/en/solutions/ht500222)
- [Lenovo: enter BIOS on IdeaPad](https://support.lenovo.com/us/en/solutions/ht500216)
- [Microsoft: use Surface UEFI](https://support.microsoft.com/en-us/surface/drivers-firmware/how-to-use-surface-uefi)
- [ASUS: enter the BIOS](https://www.asus.com/support/faq/1008829/)
- [Acer: enter the BIOS setup](https://community.acer.com/en/en/kb/articles/86-accessing-the-uefi-bios-setup)
- [Framework: enter the BIOS](https://knowledgebase.frame.work/how-do-i-enter-the-bios-on-the-framework-laptop-HydmWf5Ad)
- [Fleet: enforce disk encryption](https://fleetdm.com/guides/enforce-disk-encryption)

<meta name="articleTitle" value="Enter the BIOS on Dell, HP, Lenovo, and other PCs">
<meta name="authorFullName" value="Deelan Sabido">
<meta name="authorGitHubUsername" value="d-sabido">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-12-30">
<meta name="description" value="Find the BIOS and boot menu keys for Dell, HP, Lenovo, Surface, and other PCs, or restart into the BIOS from Windows or Linux.">
