# User-scoped profiles on multi-user Windows devices: how other MDMs do it

Research for [user-scoped-profiles.md](user-scoped-profiles.md), after iteration 8 ([results](logon-plugin-poc/results.md#iteration-8-who-gets-user-scoped-profiles-overlay-e2e12-over-e2e11-host-4585)) showed that a non-Entra Windows MDM enrollment serves one bound account. Done 2026-11-27 from vendor docs, Microsoft docs and vendor community threads; nothing here was tested on the rig yet.

## Summary

Nobody gets per-user MDM for several local Windows accounts out of Windows' MDM client itself. Microsoft only supports it for Entra ID users on Entra-joined devices. Vendors that sell multi-user Windows do one of two things:
- **Move the enrollment to whoever signs in.** Workspace ONE (Omnissa) ships this as "Windows Multiuser", default for new devices since 2024, and it works on workgroup (non-domain) devices too. It's the same idea as our option 1, and their own support staff confirm the device unenrolls if the current owner's profile is deleted, which is what we saw in iteration 8.
- **Apply user settings with their own agent.** Intune's management extension (user-context scripts and Win32 apps), Workspace ONE's "Hub Managed" mode, ManageEngine and Scalefusion apply per-user configuration from the agent at sign-in, outside the OMA-DM user channel.

New for us: Microsoft documents a supported way for a SYSTEM process to write `./User` policy settings for any user SID through the MDM WMI bridge. If it covers the CSPs Fleet's user-scoped profiles use, fleetd could apply them for every local user without touching the enrollment binding. Iteration 9 tested it: it works for policies and user certificates, for every local user, with the enrollment left where it was ([results](logon-plugin-poc/results.md#iteration-9-per-user-settings-through-the-mdm-wmi-bridge-overlay-e2e13-over-e2e11-host-4585)).

Apple has the same limit as Windows: only the enrolling local user, plus directory (network) users, get a user channel on macOS.

## Microsoft (Windows itself and Intune)

- **Multi-user MDM is an Entra feature.** Microsoft's MDM integration docs describe two enrollment types. On Entra-joined devices, "the MDM enrollment applies to every Microsoft Entra user who signs in", and the server identifies the user from an Entra user token sent with each session. For the other type, "the MDM enrollment applies to a single user who initially added their work account and enrolled the device", and the server sends that user's policies whoever is signed in. Fleetd's enrollment is the single-user kind.
- **LoginStatus confirms it.** The `com.microsoft/MDM/LoginStatus` alert reports `user` for a signed-in Entra user, `others` for a signed-in user without an Entra account, and `none` when no user is active. Iteration 8 saw `none` for unbound local users, and `user` only after rebinding.
- **Registry shape.** Community posts and Workspace ONE's own scripts describe the same two kinds of enrollment we saw. A user enrollment has `EnrollmentType` 0 and a `SID` value. An Autopilot or Entra device enrollment has `EnrollmentType` 6 and no SID, so deleting a user profile doesn't remove it.
- **Intune has no per-user MDM for local accounts.** User-targeted Intune policies follow Entra users. For shared devices Microsoft recommends device-targeted policies and the SharedPC CSP (guest accounts, account deletion). The Intune management extension runs user-context PowerShell scripts and Win32 apps in each signed-in user's session. That's an agent, not the OMA-DM user channel, and user-context scripts are ignored by design on workplace-joined devices.
- **The WMI bridge can target any user.** Microsoft's "Using PowerShell scripting with the WMI Bridge Provider" page has a section on per-user settings. Classes with `InPartition("local-user")` (the `MDM_Policy_User_Config01_*` family) can be written for a different user by setting `PolicyPlatformContext_PrincipalContext_Type` = `PolicyPlatform_UserContext` and `PolicyPlatformContext_PrincipalContext_Id` = `<user SID>` on the CIM operation. "All commands must executed under local system." It's documented and supported, unlike rebinding. What's unknown:
  - which CSPs have local-user WMI classes (Policy CSP certainly; user certificates and other CSPs not checked);
  - whether settings written this way survive and stay enforced alongside the MDM enrollment;
  - how Fleet's raw SyncML profiles map to WMI classes and properties.

  Fleetd's `mdm_bridge` table already uses the neighboring local management API (`ApplyLocalManagementSyncML`). Whether that API can target `./User` for another user isn't documented.

## Workspace ONE (Omnissa)

- **What it does.** "Multiuser: Enrolled user of the device will be updated based on the currently logged in Windows user." User-context profiles, apps and user certificates apply per user. Device-context resources apply once for everyone. It's the default enrollment mode since UEM 2406 and Intelligent Hub 2404, and admins can choose single user per organization group since 2506.
- **Who does the switching.** Their agent, the Intelligent Hub. The Hub detects the new Windows user, looks them up and calls a "user switch" endpoint. The console then shows the new enrolled user. Logs are in `C:\ProgramData\AirWatch\UnifiedAgent\Logs\DeviceReassignment-*.log`. The OMA-DM protocol has no multi-user support, so they added "enrollment, user switch, device profiles, user profiles" on top through the Hub's own channel.
- **Workgroup devices are supported.** On AD, hybrid or Entra-joined devices the reassignment is silent. "On Workgroup-joined devices, Workspace ONE is unable to lookup the required attributes needed to silently reassign the device. On those devices, the Intelligent Hub will prompt the end user to authenticate using their corporate credentials." That's our situation, and our IdP sign-in at the sign-in screen already answers "who is this local user".
- **It moves the Windows enrollment too.** An Omnissa employee on their forum: "In a Multiuser scenario, as long as you are NOT deleting the user profile of the current logged in user, i.e., current owner of the device, device should NOT unenroll." So the OMA-DM enrollment follows the current owner, and deleting that owner's profile unenrolls the device, exactly as in iteration 8. They publish a sample script that deletes old profiles except the enrolled user's, found through `HKLM\SOFTWARE\Microsoft\Enrollments`. Their older re-enroll script compares the "MDM enrollment account (SID)" with the signed-in user's SID. The docs don't say how they move the binding (two registry values like our probe, or a re-enrollment).
- **Limits they document:**
  - Users must sign out. "Performing a User Switch is not supported", and they recommend a policy to block fast user switching.
  - Serial use only. "Multiuser is not the same as multisession."
  - Checkout restrictions keep admins and help desk accounts from taking over a device's enrollment when they sign in. That's the same need as our managed local admin home binding.
  - An app assigned to user A but installed in system context is removed when user B signs in. Omnissa recommends assigning shared resources to the device.
  - User certificates are installed for each user at first sign-in and not requested again on later sign-ins.
- **Hub Managed mode.** Since 2025 or 2026 Workspace ONE also offers "Intelligent Hub Managed" mode, with no OMA-DM enrollment at all: Hub-based profiles, ADMX-backed policies, scripts, apps and certificates, multi-user included. It can "step up" to OMA-DM later, including automatically "upon user sign-in, post-enrollment, or after-device reassignment". Their reasons are the OMA-DM limits we hit: "It requires a user login to complete enrollment" and "Only one vendor can actively use the OMA-DM stack on a device at a time."

## Other vendors

- **ManageEngine Endpoint Central.** "User configurations" are applied by its agent at user logon or logoff, targeted at domain users. It's agent-based, not MDM's user channel.
- **Scalefusion.** Shared Windows devices with local or domain accounts. When a user signs in, Scalefusion finds their user group and "attaches the new profile accordingly". It requires the Scalefusion agent.
- **JumpCloud.** Has "user-level custom Windows MDM (OMA-URI) policies", bound to users or user groups, on MDM-enrolled devices with its agent. Users must sign out and back in for them to take effect, and results show an agent-style exit status, so the agent probably applies them per user. The docs don't say how.
- **Hexnode.** Shared PCs through Microsoft's SharedPC CSP, with apps assigned at device level. No per-user MDM found.
- **Cloudflare WARP** (not an MDM, same problem). One device registration per Windows user, and the client "will automatically switch device registrations when a user logs in".

## Apple, for comparison

- **Same model as Windows.** "The local user who installs the profile becomes a managed user, and the device management service only receives requests from this user. Other local users don’t become managed users." Network (directory) users become managed users when they sign in, if the server accepts their `UserAuthenticate`.
- **Jamf.** Jamf Now says the same: only the local account that enrolled the Mac gets user-level profiles. Accounts made after enrollment, for example by Jamf Connect, aren't MDM-capable. A Jamf community post says getting the user channel for a later local account has become "unobtanium" and cites Apple feedback FB9899085.
- **Fleet already lives with this on macOS.** User-scoped macOS profiles reach only the enrollment user. The difference on Windows is that the bound account in our flow is `defaultuser0`, which nobody uses.

## What this means for our options

1. **Follow the signed-in user (option 1).** No longer a fringe idea: Workspace ONE ships it as the default for Windows, workgroup devices included, with the same failure mode (deleting the current owner's profile unenrolls). Their design answers some of our open questions:
   - require sign-out, and block fast user switching;
   - have checkout restrictions, so admins never take the binding (our managed local admin);
   - have the agent identify the user, which for workgroup devices means an IdP prompt (we already have the IdP sign-in at the sign-in screen for the first user, but later users would need one too).

   Still unknown is whether they move the two registry values or re-enroll.
2. **Per-user configuration outside MDM's user channel (option 2).** It's what Intune's management extension, Workspace ONE Hub Managed, ManageEngine and Scalefusion do. The WMI bridge per-SID writes make a cheaper version possible: fleetd keeps using Windows' own CSPs for `./User` settings, for each local user, as SYSTEM, with no rebinding and no reimplementing each profile type. Coverage is the open question.
3. **Device scope plus one user (option 3).** It's Intune's guidance for shared devices and Apple's default model. It's still the fallback.

**Recommendation for iteration 9:** test the WMI bridge first, since it's supported. On the iteration 7 disk, as SYSTEM:
- write a `./User` Policy CSP setting (the `ZT-user-hide-recently-added` setting) for Jane's SID and for Bob's;
- check the values land under `PolicyManager\current\<SID>` and take effect in each session;
- check they survive a reboot and the MDM enrollment's syncs;
- check which CSPs Fleet's user-scoped profiles use have `local-user` classes, especially user certificates (ClientCertificateInstall SCEP).

If coverage is good, option 2 through the WMI bridge beats rebinding. If it isn't, prototype option 1 following Workspace ONE's design.

**Outcome:** iteration 9 confirmed the bridge for per-user policies and user certificates (PFX), enforced per session and kept through reboots and MDM sessions. The 82 per-user classes include the user Policy areas, ClientCertificateInstall (PFX and SCEP), VPNv2 and PassportForWork. ADMX-backed user policies aren't exposed, and SCEP through the bridge is untested. [user-scoped-profiles.md](user-scoped-profiles.md) now recommends this route.

## Sources

- Microsoft, [Microsoft Entra integration with MDM](https://learn.microsoft.com/en-us/windows/client-management/azure-active-directory-integration-with-mdm) (management protocol, LoginStatus)
- Microsoft, [Using PowerShell scripting with the WMI Bridge Provider](https://learn.microsoft.com/en-us/windows/client-management/using-powershell-scripting-with-the-wmi-bridge-provider) (per-user settings)
- Microsoft, [Intune management extension](https://learn.microsoft.com/en-us/intune/device-management/tools/management-extension-windows), [Shared device settings](https://learn.microsoft.com/en-us/intune/device-configuration/templates/ref-shared-device-settings-windows)
- Omnissa, [Workspace ONE UEM Windows Multiuser](https://techzone.omnissa.com/resource/workspace-one-uem-windows-multiuser) and [Multi User Support and Management](https://docs.omnissa.com/Windows_Desktop_Management-VSaaS/uemWindeskEnrollmentMultiuser/)
- Omnissa, [Management Mode Options for Workspace ONE Windows Devices](https://techzone.omnissa.com/resource/management-mode-options-workspace-one-windows-devices)
- VMware EUC blog, [Introducing Workspace ONE UEM multi-user support for Windows](https://blogs.vmware.com/euc/2023/06/introducing-workspace-one-unified-endpoint-management-multi-user-support-for-windows.html) (2023, Entra-only first phase)
- Omnissa Community, [Enroll a Windows device in device-channel mode](https://community.omnissa.com/forums/topic/71510-enroll-a-windows-device-in-device-channel-mode/) (EnrollmentType 0 vs 6, profile deletion unenrolls)
- GitHub, [WS1-ReEnroll.ps1](https://github.com/vmware-archive/euc-samples/blob/master/UEM-Samples/Utilities%20and%20Tools/Windows/Migration%20and%20Re-Enrollment/Workspace%20ONE%20Re-Enrollment/WS1-ReEnroll.ps1), [Delete_NonEnrolled_UserProfileFolders.ps1](https://github.com/helmlingp/Apps_DeleteNonEnrolledUserProfileFolders)
- ManageEngine, [User configurations](https://www.manageengine.com/products/desktop-central/help/user_configuration/user_configurations.html)
- Scalefusion, [User based profiles on Windows devices](https://help.scalefusion.com/docs/user-based-profiles-on-windows-devices)
- JumpCloud, [Create a user level custom Windows MDM (OMA-URI) policy](https://jumpcloud.com/support/create-a-user-level-custom-windows-mdm-oma-uri-policy)
- Hexnode, [Windows Shared PC mode](https://www.hexnode.com/mobile-device-management/help/windows-shared-pc-mode/)
- Cloudflare, [WARP on multi-user Windows](https://developers.cloudflare.com/cloudflare-one/team-and-resources/devices/cloudflare-one-client/deployment/mdm-deployment/windows-multiuser/)
- Apple, [Managing devices and users in macOS](https://developer.apple.com/documentation/devicemanagement/managing-devices-and-users-in-macos)
- Jamf, [User and device level configuration profiles in Jamf Now](https://support.jamf.com/en/articles/11031399-user-and-device-level-configuration-profiles-in-jamf-now), [MDM capable users](https://community.jamf.com/t5/tech-thoughts/mdm-capable-mdm-enabled-or-mdm-managed-users-why-to-not-use-user/ba-p/276926)
