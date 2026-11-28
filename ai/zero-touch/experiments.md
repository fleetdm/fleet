# Live experiments for #58692

All runs are on Windows 11 Pro 25H2 build 26200.9974, the Azure Marketplace image `MicrosoftWindowsDesktop:windows-11:win11-25h2-pro:26200.9974.261109`. The image boots under QEMU/KVM with UEFI (OVMF), swtpm TPM 2.0, an AHCI disk and an e1000e NIC (wired, NAT to the internet). Fleet server is the local dev server (`fleet.example.com`). fleetd is the released 1.61 MSI, pointed at fleet 66 "ZT research 58692" with `FLEET_URL`/`FLEET_SECRET` msiexec properties.

## The rig

- **Host.** Azure VM `zt-qemu` (Ubuntu 24.04, Standard_D4s_v4, nested virtualization, RG `FLEET-WIN-MDM`).
  - Data disk `zt-win11-base` is a managed disk created from the Marketplace image. It is generalized and never booted.
  - Each experiment boots a qcow2 overlay, so the base stays pristine and every run starts from the same state.
- **AHCI.** Azure images boot from Hyper-V storage, so `storahci\StartOverride\0` is set to 0 offline (hivex) before the first boot.
- **Instrumentation.** The QEMU guest agent runs as SYSTEM over virtio-serial, which gives a command channel during OOBE with no user account.
  - The agent MSI fails during the specialize pass (its VSS COM registration returns error 1722 and rolls back). Its files and service are therefore added offline: copied, plus the `Services\QEMU-GA` key in the SYSTEM hive. The virtio-serial driver installs fine from specialize (`pnputil`).
  - `ztprobe.exe` lists WTS sessions and starts processes in the console session, either as that session's user (`WTSQueryUserToken`) or as SYSTEM with the token's session id swapped.
  - Screenshots come from QEMU `screendump`. Clicks use QMP `input-send-event` on a USB tablet (absolute coordinates); HMP `mouse_move` is relative and useless here.
- **"OEM-shipped" device state (`factory.qcow2`).** It emulates a unit as it leaves an OEM factory: specialized, OOBE pending, no answer file.
  1. Boot the generalized base with a specialize-only answer file (computer name plus the agent driver).
  2. Reach the first OOBE screen.
  3. Delete `C:\Windows\Panther\unattend.xml`.
  4. Run `sysprep /oobe /shutdown /quiet` (no `/generalize`).
  - Sysprep first failed on the Delivery Optimization cleanup provider (`0x80070091`, directory not empty). The cause was a corrupted `DeliveryOptimization\State` folder after an earlier hard power-off; moving it aside fixed it.
- **Each experiment.**
  1. A prep script creates a qcow2 overlay over the sealed state.
  2. It mounts the Windows volume with ntfs-3g and copies a folder of files onto it. That is the "script copies the files" step, done offline, the way an OEM or reseller would from WinPE.
  3. It boots and records a timeline of console sessions, package markers, the fleetd service, MDM enrollments and local users, with a screenshot every 25-30 s.

## Runs

### Run C: files dropped onto an OEM-sealed device (answer file plus .ppkg in `C:\Recovery\Customizations`)

**Dropped offline onto `factory.qcow2`:**

- `C:\Windows\Panther\unattend.xml`, `oobeSystem` only:
  - EULA, OEM, online-account and local-account pages hidden;
  - `HideWirelessSetupInOOBE=false`, `ProtectYourPC=3`;
  - `LocalAccounts` `fleet-provision` (Administrators, display name "Setting up your device");
  - `AutoLogon` with `LogonCount=5`.
- `C:\Recovery\Customizations\zt-test.ppkg`, built with ICD. It is unsigned and unencrypted, with a single `ProvisioningCommands/DeviceContext/CommandLine` running `C:\fleet\ppkg.cmd`. That script writes a marker file and installs the fleetd MSI.
- `C:\fleet\` holding `fleetd.msi`, `ppkg.cmd` and `ztprobe.exe`.

**Network:** wired, so OOBE skips the network page by design.

| Observation | Result |
|---|---|
| Answer file honored on a sealed device with no prior answer file | **Yes.** `fleet-provision` already existed when the first OOBE page drew. OOBE showed region, keyboard and second keyboard, then "Getting things ready for you". No EULA, Microsoft account, local account or privacy page appeared |
| OOBE session | Session 1, user `defaultuser0` (local admin), from the first OOBE page until the end of OOBE. `defaultuser0` is deleted at the end |
| Auto-logon | **Yes.** After OOBE, "This might take a few minutes", then the `fleet-provision` desktop in session 2 (Start shows "Setting up your device"). `Winlogon`: `AutoAdminLogon=1`, `DefaultUserName=fleet-provision`, `AutoLogonCount=5` |
| .ppkg in `C:\Recovery\Customizations` | **Never applied.** No marker file, fleetd not installed, and no Provisioning-Diagnostics events at all for this boot. The package was still sitting in the folder |
| Window from `CreateProcessAsUser` with the `defaultuser0` token (cmd, a TopMost WinForms window) | Process runs in session 1 as `ZTOEM\defaultuser0`, but **nothing is visible**; the OOBE card stays on top |
| Same from SYSTEM with the session id swapped (TopMost WinForms window) | Process runs in session 1 as SYSTEM, **not visible** |
| Edge `--kiosk`, as `defaultuser0` | Process starts, then exits within seconds; nothing visible |
| Shift+F10 (OOBE launches cmd itself) | Visible **above** the OOBE card ("Administrator: cmd.exe"). Keyboard focus stays with OOBE until the window is clicked |
| Side effect | After the probes, OOBE showed "Something went wrong, OOBEKEYBOARD" once; "Try again" recovered it |

### Run G: generalized image, first boot (specialize runs), fleetd running during OOBE

**Setup.** The overlay sits directly on the never-booted generalized base disk, so the first boot runs the specialize pass, the same as an OEM that ships a sealed, generalized image. The dropped files are the same as Run C, plus:

- a specialize section in the answer file (rig only: virtio-serial driver);
- computer name `ZTGEN`.

| Observation | Result |
|---|---|
| .ppkg in `C:\Recovery\Customizations` on a generalized first boot | **Never applied** (again). During specialize the provisioning engine (event 90, `source = SysPrepHandler`) applied the 23 built-in packages from `C:\Windows\Provisioning\Packages` (Power.*, SecureStart, Cosa), but not ours. The later `source = ProvResetBoot` pass logged `packagePathsToAdd = <Not Present>`. So copying a file into Customizations is not what `DISM /Add-ProvisioningPackage` does; DISM presumably also registers the package |
| OOBE with network on a generalized image | Region, keyboard, second keyboard, then "Please keep your PC on" and a **reboot inside OOBE**. Afterwards: "Getting things ready", then `fleet-provision` auto-logon. The answer file survived the mid-OOBE reboot |
| fleetd installed as SYSTEM at the region page (stand-in for "fleetd baked into the image") | MSI took 71 s. Orbit enrolled in Fleet 6 s later and asked for MDM enrollment |
| **Programmatic MDM enrollment during OOBE** | **Succeeds.** Fleet `mdm_windows_enrollments` row 2638 was created at 16:26:35 with `not_in_oobe=0` and `awaiting_configuration=0`; Fleet only holds `Automatic` (Entra) enrollments at the ESP. On the device: `Enrollments\{CB006264...}` with ProviderID `Fleet` and **`SID` = `defaultuser0`** (RID 1001). Profiles started arriving within 7 s (ADMX ingestion of `FleetdEnrollSecret`). The memory note's 0x80070525 "no user logged in" failure doesn't apply, because the OOBE session counts as a logged-on user |
| Enrollment after OOBE deletes `defaultuser0` | **Survives** in the registry (still stamped with the deleted SID). Its scheduled tasks are intact. A forced sync from the `fleet-provision` session reached Fleet (management requests at 16:46:54-55) |
| After clearing auto-logon and logging `fleet-provision` off (no user signed in) | Forced sync **reached Fleet** (16:48:53) |
| After deleting `fleet-provision` and its profile (no local users signed in) | Forced sync **reached Fleet** (16:51:25). The enrollment key is still present |
| Visible effect of fleetd (with Fleet Desktop) during OOBE | None. Nothing appeared over OOBE |

Conclusion for #57796: on this build, an MDM enrollment made by fleetd inside OOBE is tied to `defaultuser0` but keeps working in device context through OOBE completion, the provisioning account's logoff and its deletion. So the "MDM lost after setup until reboot" symptom reported in #57796 is not explained by enrollment binding or account teardown alone. Applivery's claim that such an enrollment is "silently removed" didn't reproduce within the ~25 minutes observed.

### Run H: generalized image, first boot, .ppkg copied into the two specialize-time locations

**Setup.** Same as Run G, except the Customizations package is replaced by two distinct packages. Each was built with ICD. Both are unsigned and unencrypted, with different package IDs. Their command, `ppkg.cmd <name>`, logs its name, `whoami` and `query user`, then installs fleetd if it isn't there yet.

- `C:\Windows\Provisioning\Packages\zt-winprov.ppkg`
- `C:\ProgramData\Microsoft\Provisioning\zt-programdata.ppkg`

| Observation | Result |
|---|---|
| Applied? | **Both, during specialize**, with no prompt. Event 90 shows `source = SysPrepHandler`, then event 20 "Applying package 'zt-programdata.ppkg'" (16:58:06) and "Applying package 'zt-winprov.ppkg'" (16:58:07). Each logged `ProvisioningCommands/DeviceContext/.../CommandLine` |
| Context | `nt authority\system`, `query user` says "No User exists": before OOBE and before any account |
| fleetd | Installed by the first package to run (msiexec exit 0); the second skipped it. **`Fleet osquery` RUNNING when the first OOBE page appeared**, so this is the same "fleetd already present at OOBE" state as the POC image |
| Persistence | `C:\ProgramData\Microsoft\Provisioning\zt-programdata.ppkg` is still there after apply |

### Run H2: OEM-sealed device, same two .ppkg locations, plus a `FirstLogonCommands` fallback (the unattend-only path)

**Setup.** Overlay on `factory.qcow2` (specialized, OOBE pending). The same two packages as Run H are copied in. The answer file is the POC-style one with one addition: a `FirstLogonCommands` entry that writes a marker, then installs fleetd from `C:\fleet\fleetd.msi` if the `Fleet osquery` service doesn't exist.

| Observation | Result |
|---|---|
| .ppkg in `C:\Windows\Provisioning\Packages` or `C:\ProgramData\Microsoft\Provisioning` | **Neither applied.** There's no specialize pass on a sealed device, so nothing picks them up |
| OOBE | Region, keyboard, second keyboard, then **"Something went wrong, OOBEZDP"**. The zero-day update step failed (Windows Update reachability in the rig; Run G passed the same step). "Skip" continued. An end user can see this page, so the guide needs to mention it |
| Answer file and auto-logon | Honored, same as Run C |
| `FirstLogonCommands` | Ran **as `fleet-provision`** (elevated) at first logon, before the desktop. It installed fleetd, and `Fleet osquery` was Running |
| Orbit enrollment | Rejected at first with `shared_secret_for_mdm_managed_host`. That was a rig artifact: every run reused Run G's SMBIOS UUID, whose Windows MDM enrollment row still existed. After deleting that row, orbit enrolled as host 4573 |
| Programmatic MDM enrollment | Succeeded from the `fleet-provision` session. Enrollment `{C3570BB6...}` is **bound to `fleet-provision`'s SID** (RID 1001) |
| Teardown like the POC: clear auto-logon, log off, force sync | Sync reached Fleet with no user signed in |
| Then delete `fleet-provision` and its profile | **Windows deleted the MDM enrollment.** DMEDP 839 at 17:50:02: "MDM PolicyManager: Delete provider (C3570BB6...)". The `Enrollments` key and all `EnterpriseMgmt` tasks are gone. One last 3 ms `POST /management?mode=Machine` reached Fleet at 17:50:29, consistent with the unenroll alert Fleet ignores. **Fleet still shows host 4573 MDM "On (manual)"** |

**Takeaway for #57796.** The reported "devices lose MDM after setup, it comes back after a reboot" matches this:

1. With end user authentication on, orbit can't enroll until the IdP sign-in in the kiosk.
2. So Windows MDM enrollment happens in the provisioning account's session and is bound to its SID.
3. The POC's teardown deletes that account (`NetUserDel`) and profile, and Windows removes the enrollment with it.
4. It comes back once a new user session exists and orbit re-enrolls.

In Run G the enrollment was bound to `defaultuser0` instead. It survived both OOBE deleting `defaultuser0` and us deleting `fleet-provision`. Not yet isolated: whether the account delete or the profile delete triggers the removal (the run did both within a second).

## Not tested

- **`DISM /Image /Add-ProvisioningPackage`** (the documented offline path into `C:\Recovery\Customizations`). A plain file copy there did nothing in Runs C and G, so DISM must register the package somewhere; this needs DISM on Windows against an offline image.
- **Real OEM hardware and an OEM image** (an existing `Panther\unattend.xml` to merge, BitLocker "waiting for activation", OEM extensibility points, Wi-Fi-only devices).
- **Windows 11 Home**, ARM64, 24H2 and 26H1. Runs used 25H2 Pro x64 only.
- **The POC orbit build in the kiosk.** Runs used released fleetd 1.61. The POC's desktop flow was already demonstrated on real hardware in PR #57617.
- **A signed UIAccess overlay over OOBE.** `osk.exe` could not be started into the OOBE session from SYSTEM or `defaultuser0`.
