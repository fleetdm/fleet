# Windows user-scoped profiles and multiple users: design

How user-scoped Windows profiles (`./User/...`) should reach every user of a device, for zero-touch and for fleetd-enrolled hosts in general. The short version for product is in [production-flow.md](production-flow.md#more-than-one-user); research on other MDMs is in [user-scope-research.md](user-scope-research.md). The binding move to Fleet's managed local admin is explained in [production-design.md](production-design.md#why-the-managed-local-admin-account-is-required).

The target: every user on the device gets their user-scoped profiles (`./User/...`), and nothing already applied is ever rolled back. Iteration 8 ([results](logon-plugin-poc/results.md#iteration-8-who-gets-user-scoped-profiles-overlay-e2e12-over-e2e11-host-4585)) tested what Windows allows for local accounts.

## How Windows behaves

Tested on Windows 11 25H2:
- **One enrollment, one account.** A non-Entra MDM enrollment is bound to the account that was signed in when it was made, even though fleetd passes no user. Only that account gets user-scoped settings. With the OOBE enrollment that's `defaultuser0`: with Jane signed in, Windows reported LoginStatus `none` and answered user-scoped commands with 404. The same happened for a second user, Bob, while the enrollment was bound to Jane.
- **No per-user or second enrollment.** `RegisterDeviceWithManagement` on an enrolled device fails with `0x8018000A` (already enrolled), as SYSTEM with or without a UPN. A standard user can't call it at all.
- **The binding can be moved without unenrolling.** Changing the account in two registry values (`Enrollments\<id>\SID` and `Provisioning\OMADM\Accounts\<id>\Protected\AcctSid`), as SYSTEM, moved the user channel at once. Jane got `user`, Fleet delivered her held profile, and it reached verified. Then Bob got his, while Jane's stayed stored under her SID. Device profiles were untouched, and nothing was resent. Microsoft doesn't document or support this.
- **Deleting the bound user's profile deletes the enrollment.** Windows removed Fleet's enrollment within 30 s of the bound user's profile being deleted and rolled back device policies, while Fleet kept showing MDM on. Iteration 10 ([results](logon-plugin-poc/results.md#iteration-10-binding-home-deletion-trigger-bridge-gaps-and-kiosk-audit-overlays-e2e14-to-e2e18-hosts-4585-and-4586)) isolated the trigger: deleting the profile alone does it, deleting the account alone doesn't, even across a reboot. Leaving the enrollment on `defaultuser0` (a leftover profile people clean up) is a real risk, not just a missing feature.
- **A SYSTEM process can write any user's settings without touching the enrollment.** Iteration 9 ([results](logon-plugin-poc/results.md#iteration-9-per-user-settings-through-the-mdm-wmi-bridge-overlay-e2e13-over-e2e11-host-4585)) used Microsoft's documented per-user mode of the MDM WMI bridge, with the enrollment left on `defaultuser0`. As SYSTEM, it wrote `./User` Policy settings for Jane, Bob and Carol by SID, and installed a user certificate in Jane's and Bob's personal stores. Windows enforced each user's settings only in that user's session, through reboots and MDM sessions. Policies can be staged before a user's first sign-in; certificates need the user's profile to exist.

**Fleet's assumption to fix.** Fleet's hold text and docs for fleetd enrollments say Windows applies user-scoped settings to whoever is signed in (`WindowsUserScopeHoldDetailAnyUser` in `server/fleet/microsoft_mdm.go`, `docs/Contributing/mdm/windows/windows-mdm-architecture.md`). It's only true when the signed-in user is the enrollment's account. The August QA saw `user` because that enrollment had been made in the signed-in admin's session.

**How other MDMs do it** ([research](user-scope-research.md)): nobody gets this from Windows' MDM client for local accounts. Workspace ONE ships the "follow the signed-in user" approach as its default "Windows Multiuser" mode, workgroup devices included. Intune's management extension, Workspace ONE's Hub Managed mode, ManageEngine and Scalefusion apply user settings from their own agent.

## Entra users and local users

Fleet has two ways a Windows host enrolls, and they behave differently for user scope:
- **Entra enrollment** (Autopilot, Entra join in OOBE or in Settings, with Fleet as the tenant's MDM app). Windows authenticates with an Entra token, Fleet stores the user's UPN, and Windows makes a device enrollment with no bound account (`EnrollmentType` 6, no `SID`). Microsoft documents it as multi-user: every Entra user who signs in gets the user channel, and each MDM session carries that user's Entra token. Non-Entra local users on the same device get LoginStatus `others` and only device settings, in Intune and in Fleet alike. Deleting a user's profile doesn't unenroll the device.
- **fleetd enrollment** (`RegisterDeviceWithManagement` with the orbit node key, what zero-touch and every non-Entra host use). Windows makes a user enrollment bound to the account whose session it was made in (`EnrollmentType` 0 plus a `SID`), so only that account gets the user channel, and deleting it unenrolls the device (iteration 8). Not tested: what Windows does when fleetd enrolls a device that's already Entra-joined. Fleet's code assumes the user channel can resolve there.

So multi-user has to work differently on the device: Windows already serves Entra users on Entra enrollments, and nothing serves local users. Two things are the same for both, and Fleet doesn't do them today:
- **Fleet tracks user-scoped profiles per host, not per user.** Once a user-scoped profile is verified for a host, Fleet considers it done. On an Entra-joined device shared by two Entra users, the second user never gets it, because Fleet doesn't resend for them. That's from reading the code and Microsoft's docs; not tested live.
- **Fleet doesn't know who it's delivering to.** It reads LoginStatus but not which user. On Entra enrollments the user's identity is in the session's Entra token (the `AADUserToken` alert); on fleetd enrollments fleetd knows the user's SID.

## Options
1. **Per-user settings through fleetd and the WMI bridge (recommended).** Fleet tracks user-scoped profile status per host and user. fleetd (SYSTEM) applies each user's `./User` settings by SID through the bridge: at first sign-in, and when profiles change, for every local user (or every user who has signed in). It's supported, there's no bound account to move or lose, and it works with nobody signed in. Iteration 9 proved policies and user certificates. To build:
   - fleetd translates each `./User` LocURI into a bridge class, instance and property, using the CSP definitions; removal is a modify that clears the property (deleting the instance clears the whole policy area);
   - user certificates are installed at the user's first sign-in;
   - fleetd reports per-user results to Fleet.

   Iteration 10 closed the gaps: user SCEP certificates enroll through Fleet's existing SCEP proxy once the user has a logon session (active or disconnected); ADMX-backed user policies apply when fleetd escapes the XML value; plain strings work; a setting staged for a signed-out user applies at their sign-in; fast user switching works. If an MDM enrollment also sets the same user setting, MDM's value wins whatever the order. Still out of reach: ADMX-ingested (third-party) policies, which the bridge doesn't list.
2. **Follow the signed-in user.** fleetd moves the enrollment's binding (two registry values) to whoever signs in, and Fleet sends `./User` commands over MDM. Workspace ONE ships this as its default "Windows Multiuser" mode. Iteration 8 proved it, but it's unsupported, serves one user at a time, and the bound user's deletion still unenrolls the device. It's the fallback if the bridge can't cover something important.
3. **Prefer device scope, and accept one user.** Least work, but later users get no user-scoped profiles.

For Entra enrollments, keep using MDM's own user channel and add per-user tracking, so each Entra user gets the profile in their own session. fleetd's bridge could also serve Entra users, but two channels writing the same user settings would need a rule for which one wins.

Whichever option is chosen, **fleetd moves the binding off `defaultuser0` right after setup**. That's a two-value change with no rollback, and it removes the risk of a silent unenroll when someone cleans up the leftover setup profile. Iteration 10 tested two homes:
- **Fleet's managed local admin (`_fleetadmin`).** Works, through reboots. It has no profile until someone signs in to it; after a break-glass sign-in, deleting that profile would unenroll the device.
- **SYSTEM (`S-1-5-18`).** Works through reboots and both sync paths, and its profile can't be deleted. But Windows then reports LoginStatus `user` and applies `./User` commands to SYSTEM with 200, so Fleet must not send user-scoped commands over MDM to such a host or treat `user` as a person. With option 1 Fleet doesn't send them over MDM anyway.

Recommendation: SYSTEM, paired with option 1. Both homes are unsupported by Microsoft.

## Recommendation

Go with option 1. Next steps:
- test fleetd enrolling an already Entra-joined device;
- prototype the LocURI-to-class translation (including XML escaping for ADMX-backed values) for the profiles customers actually ship.

## Open questions

- ADMX-ingested (third-party) user policies, which the bridge doesn't list.
- What Windows does when fleetd enrolls a device that's already Entra-joined.
- Which users fleetd applies to: every local account, or only accounts that have signed in.
- When fleetd requests user certificates: SCEP needs the user's logon session, so at sign-in, not before.
