# Q2: zero-touch without a Fleet-built Windows image

Research for [#58692](https://github.com/fleetdm/fleet/issues/58692), condition of satisfaction 2. The question: instead of Fleet building and testing a full Windows 11 image per customer and handing it to the OEM ([guide](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot), Step 2), can a provisioning package (.ppkg), or a script that copies the .ppkg and unattend.xml onto the OEM's own image, do the same job? Why it matters: no per-vendor image to keep current (drivers), and devices keep the Windows build the OEM ships.

Labels: **[Doc]** Microsoft or vendor documentation, **[Live]** reproduced on our rig (see [experiments.md](experiments.md)), **[Comm]** community report, **[Inf]** inference.

## Short answer

**Yes. Fleet doesn't need to build a Windows image.** Two files applied to the OEM's own image reproduce the POC's starting state: an unattend.xml plus the fleetd MSI, and optionally a .ppkg. All of the following was live-tested on Windows 11 Pro 25H2 ([experiments.md](experiments.md)).

- **The answer file does the important part, on any device state.** A POC-style `C:\Windows\Panther\unattend.xml`, copied offline onto a device that has never seen it, was honored on both an OEM-style sealed device and a generalized image:
  - OOBE showed only region and keyboard (the network page appears when there's no wired link);
  - every account and privacy page stayed hidden;
  - `fleet-provision` auto-logged on.
  - (Runs C, G, H, H2.)
- **Installing fleetd: it depends on what state the OEM ships the device in.**
  - **Generalized, specialize still pending on first boot** (an image applied and shipped without booting): a .ppkg simply **copied** into `C:\Windows\Provisioning\Packages` or `C:\ProgramData\Microsoft\Provisioning` is applied during specialize, unsigned and with no prompt. It runs its command as SYSTEM before OOBE, and fleetd is running at the first OOBE page (Run H). That's the POC image's state.
  - **Already specialized and resealed with `sysprep /oobe`** (booted at the factory): neither location is picked up (Run H2). A `FirstLogonCommands` entry in the same answer file installs fleetd at the temporary account's first logon, elevated, before its desktop appears. That worked (Run H2).
  - One recipe covers both states: ship the .ppkg (early path) **and** the `FirstLogonCommands` fallback.
- **Not working by plain copy: `C:\Recovery\Customizations`.** A .ppkg copied there was ignored on both device states (Runs C and G). The documented route is `DISM /Image /Add-ProvisioningPackage`, which presumably registers the package as well as copying it; that's untested.
- **Who copies the files.** Someone still has to: the OEM factory service, a reseller, or IT from a WinPE USB stick. Offline, that's a two-file copy with no first boot and no reseal. That's what the rig did with ntfs-3g.

## 1. What the Fleet image actually contributes

The POC image (PR #57617, the confidential `tools/windows-zero-touch-image` README) is a sysprepped Windows 11 WIM. It contains three things that matter:

1. **fleetd installed**, so it starts at first boot and enrolls once the device is online.
2. **An answer file (unattend.xml)** whose `oobeSystem` pass:
   - keeps the network page (`HideWirelessSetupInOOBE=false`);
   - hides the EULA, Microsoft account and local-account pages;
   - creates the hidden local admin `fleet-provision` (`UserAccounts/LocalAccounts`);
   - auto-logs it in (`AutoLogon`).
3. **Windows itself**, at whatever build Fleet captured, with whatever drivers Fleet put in.

Only the third needs an image. The first two are files and settings that can be added to someone else's image.

## 2. Capability map: .ppkg vs unattend.xml

| Requirement | .ppkg alone | unattend.xml alone | Source |
|---|---|---|---|
| Install fleetd MSI as SYSTEM | **Yes.** `ProvisioningCommands` runs "in system context", during OOBE "immediately after the package is applied ... before the user account configuration options are presented"; 30 min timeout | No payload carrier. Can run an MSI already on disk from specialize `RunSynchronous` (SYSTEM, only if specialize runs on the end user's first boot) or `FirstLogonCommands` (as the logging-on admin). `SetupComplete.cmd` is disabled with OEM product keys | [script-to-install-app](https://learn.microsoft.com/en-us/windows/configuration/provisioning-packages/provisioning-script-to-install-app), [SetupComplete](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/add-a-custom-script-to-windows-setup) |
| Create the hidden local admin | Yes (`Accounts/Users`) | Yes (`UserAccounts/LocalAccounts`); creating one "skips the account creation phase during OOBE" | [wcd-accounts](https://learn.microsoft.com/en-us/windows/configuration/wcd/wcd-accounts), [AutoLogon](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/unattend/microsoft-windows-shell-setup-autologon) |
| Auto-logon that account once | **No native setting.** Assigned Access `AutoLogonAccount` creates a standard user, which doesn't fit. A `ProvisioningCommand` writing the Winlogon values is the only route (untested; moot, since the answer file is needed anyway) | **Yes** (`AutoLogon` with `LogonCount`) [Live] | [assigned access](https://learn.microsoft.com/en-us/windows/configuration/assigned-access/configuration-file) |
| Keep only the network page | **No.** OOBE has two ppkg settings, `HideOobe` (all or nothing) and `EnableCortanaVoice` | **Yes.** `HideWirelessSetupInOOBE=false`, `HideOnlineAccountScreens=true`, `LocalAccounts`, `ProtectYourPC=3` | [wcd-oobe](https://learn.microsoft.com/en-us/windows/configuration/wcd/wcd-oobe), [OOBE](https://learn.microsoft.com/en-us/windows-hardware/customize/desktop/unattend/microsoft-windows-shell-setup-oobe) |
| Region, language, keyboard | No (time zone only) | Yes (`International-Core`) | [wcd-time](https://learn.microsoft.com/en-us/windows/configuration/wcd/wcd-time) |
| Wi-Fi profile (pre-known SSID) | Yes (`ConnectivityProfiles/WLAN`) | No native setting | [wcd-connectivityprofiles](https://learn.microsoft.com/en-us/windows/configuration/wcd/wcd-connectivityprofiles) |

**Conclusion.** A .ppkg alone can't reproduce the POC's OOBE: it has no autologon and no "network page only" mode. The unattend.xml is the essential artifact, and the .ppkg is optional, a signed and encrypted carrier for the fleetd MSI. This is exactly the pair Workspace ONE ships: "Factory Provisioning for Workspace ONE requires a pair of files, the PPKG and the unattend.xml" ([Omnissa TestDrive KB](https://kb.td.omnissa.com/TestDrive%20Knowledge%20Base/TestDrive%20KB%20Directory/Demo%20Guides/Workspace%20ONE/Drop%20Ship%20Provisioning%20for%20Workspace%20ONE/)). [Doc] [Inf]

## 3. Getting the files onto a device without building an image

**Unattend.xml.** Microsoft documents editing an existing image's answer file offline: "Modify or replace the file: \Windows\Panther\unattend.xml in the mounted image ... When Windows Setup runs, it finds and uses this answer file" ([setup automation](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/windows-setup-automation-overview)). [Doc]

- Setup "searches for answer files at the beginning of each configuration pass". The implicit search order puts `%WINDIR%\Panther` ahead of `%WINDIR%\System32\Sysprep` and removable media. An OEM image that already carries a cached `Panther\unattend.xml` must have Fleet's settings merged into it, not dropped beside it. [Doc] [Inf]

**.ppkg.** [Doc] [Comm]

- "The provisioning engine always applies provisioning packages persisted in the C:\Recovery\Customizations folder ... during Windows Setup OOBE pass regardless of whether the package is signed and trusted" ([how it works](https://learn.microsoft.com/en-us/windows/configuration/provisioning-packages/provisioning-how-it-works)).
- `DISM /Image:W:\ /Add-ProvisioningPackage` puts it there offline. Push-button reset reapplies packages from that folder ([recovery customizations](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/recovery-strategy-for-common-customizations)).
- A 2019 community report says a DISM-added package didn't run at first OOBE on 1903, and an MSP reports `HideOobe` ineffective after resets on 24H2.
- **Live (25H2):**
  - A package **copied** into `C:\Recovery\Customizations` never ran, on a sealed device (Run C) or on a generalized first boot (Run G). The engine's reset handler logged `packagePathsToAdd = <Not Present>`.
  - Packages **copied** into `C:\Windows\Provisioning\Packages` and `C:\ProgramData\Microsoft\Provisioning` both ran during specialize on a generalized first boot (Run H). Event 90 shows `source = SysPrepHandler`, then event 20 "Applying package 'zt-programdata.ppkg'" and "Applying package 'zt-winprov.ppkg'". They were unsigned and nobody was prompted. They did **not** run on a sealed device (Run H2).
  - `%ProgramData%\Microsoft\Provisioning` matches what Hexnode documents for its drop-ship flow. `C:\Windows\Provisioning\Packages` is where the OS's own Power and SecureStart packages live; both are undocumented as customer input folders. [Live] [Comm]
- USB at the first OOBE screen (Fleet's current [ppkg guide](https://fleetdm.com/guides/preinstall-fleets-agent-on-windows-with-a-provisioning-package)) needs a person at the device.
- `Install-ProvisioningPackage -QuietInstall` works online, for example from audit mode.

**Three ways to apply the files, from most to least scalable.** [Doc] [Inf]

1. **OEM factory service** (no Fleet image): the OEM applies Fleet's .ppkg plus unattend.xml to its own standard image.
   - **Precedent: Workspace ONE Drop Ship Offline at Dell.** "Configurations, settings, and applications are preloaded at the Dell factory" ([VMware blog](https://blogs.vmware.com/euc/?p=21108)). The provisioning is done in audit mode with the WS1 tool, then sysprep.
   - **Dell.** The Dell Configuration Services description says the "Provisioning package must be created using the third-party provisioning console" ([Dell SD](https://i.dell.com/sites/csdocuments/Legal_Docs/en/us/dell-configuration-services-sd-en.pdf)). Dell scopes this service to partner consoles, so Fleet would need a Dell partner arrangement, or a Dell custom-configuration engagement per customer. Dell also sells "Dell Ready Image" (clean OEM image), Image Assist (custom WIM, today's path) and Connected Configuration ([Dell KB](https://www.dell.com/support/kbdoc/en-us/000133313/configuration-services-factory-imaging-solutions)).
   - **HP.** Advertises a "Provisioning Package Create Service" and install service (per a third-party copy of HP's data sheet). Priced "at a fixed price per unit or on a per-order basis" ([HP](https://www.hp.com/uk-en/services/lifecycle/configuration.html)).
   - **Lenovo.** Imaging Technology Center; an older brochure mentions an "Essential Image Load for customers who plan to use a dynamic provisioning package" (snippets only, pages blocked).
2. **Reseller or IT bench, offline (no first boot).** Boot WinPE from USB and run one `.cmd` from the stick, then shut down. The OOBE-pending state and activation are untouched; it takes a few minutes per device. The script copies:
   - the answer file into `Windows\Panther\unattend.xml`, merging with any OEM file already there;
   - the fleetd MSI to a fixed path;
   - the .ppkg into `ProgramData\Microsoft\Provisioning`.

   The rig did exactly this, with ntfs-3g instead of WinPE. DISM isn't needed. [Live]
3. **Reseller or IT bench, online.**
   - Do one of:
     - at the first OOBE screen, press Ctrl+Shift+F3 (audit mode), run `Install-ProvisioningPackage -QuietInstall`, then `sysprep /oobe /unattend:fleet.xml /shutdown`; or
     - press Shift+F10 at OOBE and run the same reseal.
   - No `/generalize`, so no re-specialize.
   - "Sysprep /oobe" is the standard OEM reseal step ([audit mode](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/boot-windows-to-audit-mode-or-oobe)).
   - The rig built its "OEM-sealed" baseline exactly this way: Shift+F10-equivalent at the first OOBE screen, then `sysprep /oobe /shutdown /quiet` as SYSTEM. [Live]
   - Gotcha: sysprep refused at first with `0x80070091` from the Delivery Optimization cleanup provider (`DeliveryOptimization\State` not empty). After an unclean shutdown, a bench script must clear or move that folder first. [Live]
   - Option 2 is simpler and avoids reseal entirely: on a sealed device, the offline-dropped answer file plus the `FirstLogonCommands` fallback is enough (Run H2).

None of these is end-user zero-touch for a device bought off the shelf. Someone who handles the box before the end user does has to apply the files. That's true today too: the OEM loads Fleet's image. The change is that the OEM, reseller or IT now applies two small files to the OEM's image instead of replacing it.

## 4. What this fixes and what it doesn't

Fixes [Doc] [Inf]:

- **No per-model image.** The OEM's own image carries its drivers and recovery setup. HP: with a custom image "all the testing and confidence provided by the HP factory image is lost" (HP Corporate-Ready whitepaper L60467-003).
- **Current Windows build** at ship time, instead of the build Fleet captured.
- **No reimaging-rights question.** Microsoft: "OEM images cannot be used in the scenario where you wish to deploy a standard image" ([reimaging rights](https://www.microsoft.com/licensing/guidance/Reimaging-rights)). Adding files to the OEM's image sidesteps the custom-WIM licensing discussion.
- **Recovery.** A .ppkg in `C:\Recovery\Customizations` survives "Reset this PC", so a reset device re-runs fleetd provisioning. The unattend.xml goes in `C:\Recovery\AutoApply\unattend.xml` for the same. Caveat: "If both extensibility points are configured and Auto-apply folders are present ... the Auto-apply folders will be ignored", and OEM images often use extensibility points.

Doesn't fix:

- **OEM bloatware**, unless the customer orders a clean OEM image (Dell Ready Image, HP Corporate-Ready).
- **The Windows feature version**, which still follows the OEM's ship schedule. A .ppkg can't change it.
- **Windows 11 Home.** No MDM, and OOBE requires network and a Microsoft account.

## 5. Platform risks to track

- **Microsoft is closing local-account paths in OOBE.** Insider 26220.6772: "We are removing known mechanisms for creating a local account in the Windows Setup experience (OOBE)" ([Windows Insider blog](https://blogs.windows.com/windows-insider/2025/10/06/announcing-windows-11-insider-preview-build-26220-6772-dev-channel/)). This targets interactive bypasses (`ms-cxh:localonly`, BypassNRO). Answer-file `LocalAccounts` remain documented, and the press says enterprise provisioning is unaffected. Both the image and the imageless approach depend on it, so it's worth a regression run on each new feature update. On 25H2 26200.9974 the answer file's `LocalAccounts`, hidden pages and `AutoLogon` all worked (Runs C, G, H2). [Live]
- **OOBE "Something went wrong" pages.** With network, OOBE runs a zero-day update step. It rebooted mid-OOBE in Run G and failed with **OOBEZDP** in Run H2 ("Skip" continued). The answer file survived the mid-OOBE reboot. End users can see these pages, so the guide and support docs should mention "Skip / Try again". [Live]
- **`HideEULAPage`** is documented for "testing prior to shipment". An OEM-applied answer file should leave the EULA page visible.
- **ARM64.** Unattend components need `processorArchitecture="arm64"`, and the .ppkg needs the arm64 fleetd MSI.
