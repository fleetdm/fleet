# Logon-screen plugin POC (Flow C, hard gate): results

**It works on Windows 11 Pro 25H2 (26200.9974).** On a clean generalized image with files copied in offline, the device finished OOBE at the logon screen with no auto-logon. Fleet's read-only progress window appeared over the logon screen and showed a QR sign-in, then setup progress. When setup was ready, the window closed and the "Set up this computer" tile revealed the password fields. The plugin created the end user's account and signed them straight in. The MDM enrollment made during OOBE survived and kept syncing with Fleet. Plan: [plan.md](plan.md). Flow C is described in the [README](../README.md#logon-screen-plugin-vs-temporary-account).

Faked or simulated, as planned: the IdP sign-in (a host command drops a stub identity; the QR code links nowhere), and four of the six setup steps (timed delays). The first two steps gated on real signals: orbit's node key and the Fleet MDM enrollment.

**Iteration 2 (enroll during OOBE, hold controls until the IdP sign-in) also works, with one exception.** Device controls arrive at the logon screen in under a minute after the sign-in. User-scoped profiles don't reach the end user. , from iteration 4 (native window, Retry, Fleet Desktop; 105 s, captioned). Iteration 4 also includes a WebView2 spike: Fleet's web page can't run on the sign-in screen with a small change.

**Iteration 5 shows Fleet's existing web setup page on the sign-in screen.** A hidden low-privilege account runs WebView2 there, and the page shows Fleet's real Windows setup experience live. It costs three narrow security grants and a browser running before sign-in, and it's slower than the native window: the QR code appears 14 s after the sign-in screen with a prewarm during OOBE, 66 s without, against 3 s for the native window.

**Iteration 6 moves the IdP sign-in into that web page, using Fleet's existing Windows end user authentication unchanged.** The end user signs in with a local test IdP on the sign-in screen; Fleet links the account, fleetd enrolls and Fleet's setup experience runs. Nothing on the server is faked anymore. The cost: MDM can only enroll after the first sign-in, so profiles arrive on the desktop, though the user-scoped one now reaches the end user. The lock screen no longer appears before the password step.

**Iteration 7 keeps the IdP sign-in in the web view but moves MDM back into OOBE, with profiles held until the sign-in.** fleetd and MDM enroll during OOBE into a hold fleet; on the sign-in screen Jane signs in with the IdP on Fleet's own page, Fleet links the account to the already enrolled host, and the host is released. Device profiles were verified at the sign-in screen 2 minutes later, before Jane had an account. The password step now offers only Fleet's tile (no "Other user"), and the video shows OOBE's region and keyboard pages. Fleet's SSO and account linking are real; one rig script stands in for three server changes (recording the prompt for an enrolled host, recording the end user, releasing the hold). User-scoped profiles still don't reach the end user, as in iterations 2 to 5.  Requirements so far, for the production version: [requirements.md](requirements.md).

**Iteration 9 finds a supported way to give every local user their user-scoped settings, with no rebinding.** As SYSTEM, the MDM WMI bridge wrote `./User` Policy settings and installed a user certificate for each local user by SID, while Fleet's enrollment stayed bound to `defaultuser0`. Windows enforced each user's settings only in that user's session, and they survived reboots and MDM sessions. Policies can be staged before a user's first sign-in; certificates can't. Fleetd's existing local-management API can't do this: it writes only for its caller and is refused when impersonating a standard user.

**Iteration 10 closes the remaining rig questions before production.** Deleting the bound account's profile, not the account, is what unenrolls a device; deleting only the account leaves MDM working. Binding the enrollment to `_fleetadmin` (no profile) or to SYSTEM (`S-1-5-18`) kept MDM working through reboots, and SYSTEM has no profile anyone can delete. Through the WMI bridge, SCEP user certificates enrolled through Fleet's SCEP proxy (the user must have a logon session), ADMX-backed user policies and plain strings applied, and an MDM enrollment's value beats the bridge's. Fast user switching works. The kiosk audit found no way out of the web view, but two ways around the gate that production must close: Shift+F10 during OOBE, and Shift+Restart into Windows Recovery, whose Command Prompt can edit the OS volume when it isn't encrypted.

**Iteration 8 answers how user-scoped profiles can reach the end user, and every later user.** Windows binds a non-Entra MDM enrollment to one local account, and only that account gets user-scoped settings: OOBE's `defaultuser0` here, so Jane got LoginStatus `none` and 404s. Windows refuses a second or per-user enrollment (`0x8018000A`, already enrolled). Changing the account the enrollment is bound to (two registry values) worked without unenrolling: Jane got `user`, Fleet delivered her held profile, and later Bob got his while Jane's stayed in place. Deleting the bound account made Windows delete the enrollment and roll back device policies, while Fleet still showed MDM on.

## Iteration 10: binding home, deletion trigger, bridge gaps and kiosk audit (overlays `e2e14` to `e2e18`, hosts 4585 and 4586)

Everything still open after iteration 9 that the rig can answer. Overlays `e2e14` to `e2e16` start from `e2e11` (enrollment bound to `defaultuser0`, Jane signed up), `e2e17` from `e2e13` (iteration 9's users and bridge settings), and `e2e18` is a fresh OOBE run from the iteration 7 drop (UUID 42, host 4586) for the audit.

**Where the enrollment lives, and what kills it.** Fleet's managed local admin was turned on for fleet 66, so fleetd created `_fleetadmin` (…-1004, hidden, never signed in, no profile).

| # | Test | Result |
|---|---|---|
| 1 | Binding moved to `_fleetadmin` (the two registry values), new device profile | Verified 2 minutes later. LoginStatus stays `none` |
| 2 | Reboot, another device profile | Binding still on `_fleetadmin`, profile verified |
| 3 | MDM certificate renewal (`deviceenroller /c /r /d`, and the renewal task, with `RenewTimestamp` cleared) | No attempt: the certificate isn't in its renewal window. Fleet has no WSTEP renewal endpoint anyway ([#50611](https://github.com/fleetdm/fleet/issues/50611)), so renewal can't succeed today for any binding |
| 4 | `_fleetadmin` deleted (account only; it has no profile) | Enrollment untouched for 2 minutes, then a device profile verified, then a reboot and still enrolled, with the binding pointing at a SID that no longer exists. fleetd hadn't recreated the account by then |
| 5 | Fresh overlay: only `defaultuser0`'s profile deleted (`Win32_UserProfile`), account kept | 24 s later event 839 "Delete provider" for Fleet's enrollment, `HidePowerButton` rolled back to 0, `EnrollmentState` 4, and no MDM session reached Fleet again. The enrollment keys and tasks stayed behind |
| 6 | Fresh overlay: only `defaultuser0`'s account deleted (`Remove-LocalUser`), profile kept | Nothing for 2 minutes, nothing after a reboot, device profile verified afterwards |
| 7 | Binding moved to SYSTEM (`S-1-5-18`), device profile | Verified. LoginStatus became `user` |
| 8 | With the SYSTEM binding, a raw `./User` Replace over MDM | 200, stored under `PolicyManager\current\S-1-5-18`: it applies to SYSTEM, which isn't anyone's desktop |
| 9 | With the SYSTEM binding: `Schedule #1` (scheduled poll), fleetd's `deviceenroller /o <id> /c`, reboot plus a device profile | All worked. The "Schedule to run OMADMClient by client" task returned `0x80070002` when started directly, though it succeeded when `deviceenroller` started it |

**Gaps left by iteration 9, through the WMI bridge** (Jane …-1003 and Bob …-1004; the binding was moved to Jane for the conflict test):

| # | Test | Result |
|---|---|---|
| 10 | SCEP for Jane through `MDM_ClientCertificateInstall_Install03` and `EnrollMethod`, pointed at Fleet's custom SCEP proxy (`LOCALSCEP`), nobody signed in | Failed: "An attempt was made to reference a token that does not exist" (event 301). The SCEP CSP needs the user's logon token |
| 11 | The same with Jane signed in | Status 1. Fleet's proxy answered GetCACert and PKIOperation, and the certificate landed in Jane's personal store (her profile's `SystemCertificates\My`), not the machine's or SYSTEM's. The rig inserted the certificate and challenge rows Fleet would create when it prepares the profile |
| 12 | Fast user switching: Jane disconnected, Bob active; SCEP for each | Both status 1. A disconnected session is enough |
| 13 | Plain string (`KioskBrowser/DefaultURL`) for Jane | Created and read back |
| 14 | ADMX-backed user policy (`Autoplay/TurnOffAutoPlay`) with a raw `<enabled/>` value | "A general error occurred", in user and device scope alike |
| 15 | The same with the XML escaped (`&lt;enabled/&gt;…`) or wrapped in CDATA | Applied. Jane's hive got `NoDriveTypeAutoRun` = 255 |
| 16 | The same for Bob while signed out (value 181), then Bob signs in with fast user switching | Applied at his sign-in: 181 for Bob, 255 for Jane. Each user's Start settings stayed separate too |
| 17 | Conflict: the bridge set `HideRecentlyAddedApps` = 1 for Jane, then MDM set 0 | MDM won (`_WinningProvider` = Fleet's enrollment) |
| 18 | Then the bridge set 1 again (and 0, then 1) | MDM still won. Order doesn't matter: the MDM enrollment outranks the bridge |
| 19 | Then MDM deleted its value | The bridge's 1 came back |
| 20 | With LoginStatus `user` from the move to Jane, Fleet released the held user SCEP profile | Fleet delivered it over MDM to Jane too (a second certificate), as designed for a bound user |

**Kiosk audit, on a fresh run** (`e2e18`). At Fleet's sign-in page and the setup page:

| Tried | Result |
|---|---|
| Win, Win+R, Alt+Tab, Alt+F4, Ctrl+Shift+Esc, Ctrl+Alt+Del, F12, Ctrl+O/P/U, Ctrl+Shift+I, right-click, Shift+F10 | Nothing happened. The page stayed |
| "Why am I seeing this?", "Read about transparency" (Fleet), the IdP's footer link (external) | Blocked by the navigation allowlist |
| Shift five times | Windows' Sticky Keys prompt (Yes/No, no links) |
| Win+U | The accessibility flyout. Narrator, voice access and the on-screen keyboard all start. Voice access's help items are greyed out and its settings only offer microphone, speech and language options; the keyboard's Options dialog has no help links on the sign-in desktop. None of them opened a browser, a file dialog or a shell |
| Power and network buttons | Covered by the web view while it's up |

At the password step:

| Tried | Result |
|---|---|
| Network button | Status and airplane mode only |
| Power, Shut down, then power on | Back to the password step with only Fleet's tile, after the lock screen |
| Power, Shift+Restart | Windows Recovery. Troubleshoot offers Reset this PC (it reached the reinstall choice without credentials) and Advanced options > Command Prompt, which opened as Administrator with no prompt and listed `D:\ProgramData\FleetZT` including `state.json`. The rig's drive isn't encrypted; the option itself says you need to unlock the OS drive |
| During OOBE, Shift+F10 | Administrator command prompt, as on any Windows device |

**Findings:**
- **Profile deletion is the trigger, not account deletion.** Windows unenrolls when the bound user's profile is deleted (24 s, policies rolled back, no further sessions). Deleting only the account changes nothing, even across a reboot, and leaves a binding to a SID that no longer exists. So the risky accounts are the ones with a profile: `defaultuser0` (profile left over from OOBE), the end user, and the managed admin once someone has signed in to it, after which a profile cleanup (a "delete profiles older than N days" policy, `delprof2`, a script) would unenroll the device.
- **SYSTEM is a sturdier home than `_fleetadmin`.** Its profile can't be deleted, it isn't an account anyone removes, and MDM worked through reboots and both sync paths. The catch: Windows reports LoginStatus `user` and applies `./User` commands to SYSTEM with 200, so Fleet must never send user-scoped commands over MDM to these hosts (option 1 sends them through fleetd's bridge instead) and must not read `user` as a real person. `_fleetadmin` works too, as long as nobody signs in to it. Both are unsupported.
- **The bridge covers what customers ship.** User SCEP certificates work through Fleet's existing SCEP proxy once the user has a logon session (active or disconnected), ADMX-backed user policies work when fleetd escapes the XML value, plain strings work, and a setting staged for a signed-out user applies at their sign-in. Remaining gaps: ADMX-ingested (third-party) policies, which the bridge doesn't list.
- **MDM outranks the bridge.** If an MDM enrollment also sets a user setting, its value wins whatever the order; removing it lets the bridge's value through. On a fleetd host Fleet wouldn't send both, so this mainly matters for Entra hosts if fleetd's bridge ever serves them.
- **No way out of the web view.** Every shortcut, link and accessibility tool tried stayed on the sign-in desktop with nothing to launch.
- **Two ways around the gate that production must close.** Shift+F10 during OOBE opens an administrator prompt (Windows' `DisableCMDRequest.TAG` turns it off). Shift+Restart, or three failed boots, opens Windows Recovery, whose Command Prompt can rewrite the OS volume, including the gate's state and the plugin's registration, unless the drive is BitLocker-encrypted, and Reset this PC wipes the device. Production needs BitLocker on before the gate (so Recovery asks for the recovery key), the gate's state in a place offline edits can't fake (the server's answer, not a local file), and a decision on Reset this PC (it starts setup over, which is acceptable if the provisioning files survive it).

## Iteration 9: per-user settings through the MDM WMI bridge (overlay `e2e13` over `e2e11`, host 4585)

[Research](../user-scope-research.md) found that Microsoft documents a way for a SYSTEM process to write per-user MDM settings for any user SID: the MDM WMI bridge with `PolicyPlatformContext_PrincipalContext_Type` = `PolicyPlatform_UserContext` and `PolicyPlatformContext_PrincipalContext_Id` = `<SID>`. This iteration tests it on the iteration 7 device. The enrollment stayed bound to `defaultuser0` throughout, and Fleet reported LoginStatus `none` with Jane signed in. Users: Jane (…-1003), Bob (…-1004, new) and Carol (…-1005, new, never signed in). Tools: the rig (set, get or delete one integer property for a SID), the rig (PFX into a user's store), the rig (list per-user classes) and the rig (fleetd's `mdm_bridge` code with writes allowed, optionally impersonating a session's user).

| # | Test | Result |
|---|---|---|
| 1 | Which bridge classes take per-user writes (`InPartition("local-user")`) | 82 of 465. They cover the per-user Policy CSP areas (Start, Experience, Desktop, Privacy, Notifications, Browser, FileExplorer and 20 more), ClientCertificateInstall (PFX and SCEP, with an `EnrollMethod`), VPNv2, PassportForWork and ActiveSync. ADMX-ingested policies aren't there |
| 2 | Jane signed in, enrollment on `defaultuser0`. As SYSTEM, `Start/HideRecentlyAddedApps` = 1 for Jane's SID | Created. Value under `PolicyManager\current\<Jane's SID>\Start`, winning provider `601C34AF-…` (`WMI_Bridge_SCCM_Server`). Fleet's enrollment untouched |
| 3 | Bob (no profile yet) gets `Start/HideFrequentlyUsedApps` = 1 | Created under Bob's SID only. Jane doesn't have it |
| 4 | Enforcement, checked in Settings > Personalization > Start | Jane: "Show recently added apps" off and greyed, "Show most used apps" changeable. Bob: the opposite. Each user gets only their own settings |
| 5 | Reboot (twice), then an MDM session (a queued Get returned 200) | All values still there and enforced. The MDM session leaves the bridge's provider alone |
| 6 | PFX into Jane's personal store via `ClientCertificateInstall/PFXCertInstall` for her SID | Event 310, installed. `certutil -user -store My` as Jane shows it with a non-exportable private key. Not in the machine store or SYSTEM's |
| 7 | The same for Bob after his first sign-in | Installed |
| 8 | Carol, never signed in: a policy and a PFX | Policy stored under her SID. PFX failed (event 404, ClientCertificateInstall): there's no profile to hold the store |
| 9 | Deleting an instance (removal) | Deleting Bob's `Start` instance cleared both of his Start settings, not just the targeted one. The instance is the policy area, so removing one setting means a modify, not a delete |
| 10 | Start menu's `HideAppList` for Bob | Stored, but Windows 11's Start menu still showed the app list after a fresh sign-in. This setting doesn't seem to apply to the new Start menu; not a bridge issue |
| 11 | fleetd's local-management API (`ApplyLocalManagementSyncML`) with a `./User` Replace, as SYSTEM | 200, but written for SYSTEM (`PolicyManager\current\S-1-5-18`), under the `Local_Management` provider |
| 12 | The same, impersonating Jane's session token | `0x80070005` (access denied) |

**Findings:**
- **The WMI bridge does what rebinding did, supported and without moving anything.** SYSTEM can write each local user's user-scoped settings and user certificates by SID. Windows enforces them only in that user's session, keeps them through reboots, and Fleet's MDM sessions don't touch them. The bound account no longer matters for user settings.
- **Policies can be staged before first sign-in; certificates can't.** fleetd would install user certificates when the user first signs in (or when a profile appears), the way Workspace ONE requests them at first sign-in.
- **Fleet's raw SyncML profiles don't apply as-is.** The bridge is class- and property-based, so fleetd would translate each `./User` LocURI into a WMI class, an instance (the policy area) and a property. The CSP's DDF (or the class list on the device) gives that mapping. Removal is per property (a modify to clear it). The local-management API that takes raw SyncML can't target other users.
- **Not tested:** a SCEP enrollment through `MDM_ClientCertificateInstall_Install03.EnrollMethod` for a user (needs a SCEP server); ADMX-backed user policies (not in the bridge); string and XML policy values; how Windows picks a winner when the bridge and an MDM enrollment set the same user setting; fast user switching.

## Iteration 8: who gets user-scoped profiles (overlay `e2e12` over `e2e11`, host 4585)

Victor rejected unenroll and re-enroll as the end user (it rolls back profiles and certificates) and wants every user of a device to get user-scoped profiles. This iteration tests what Windows allows, on the iteration 7 device: MDM enrolled during OOBE, Jane's account created at the sign-in screen, the user-scoped profile `ZT-user-hide-recently-added` held by Fleet ("Waiting for an end user to sign in"). The overlay keeps `e2e11` untouched. Tools: the rig calls `RegisterDeviceWithManagement` and `IsDeviceRegisteredWithManagement` as fleetd does; the rig changes the enrollment's account. User-scoped commands were sent straight to the device through Fleet's command queue, bypassing Fleet's hold, and LoginStatus was read by clearing Fleet's stored value before each session (Fleet writes it only on change).

**Where the binding lives.** Fleet's enrollment (`HKLM\SOFTWARE\Microsoft\Enrollments\D397AEED-...`, empty UPN, EnrollmentType 0) has `SID` = `defaultuser0` (S-1-5-21-...-1001, disabled since OOBE). The same SID is in `HKLM\SOFTWARE\Microsoft\Provisioning\OMADM\Accounts\<id>\Protected\AcctSid` and in the arguments of two of the enrollment's scheduled tasks (OS edition and S mode alerts). Nothing under PolicyManager references it.

| # | Test | Result |
|---|---|---|
| 1 | Jane signed in at the console, MDM session | LoginStatus `none` (not even `others`) |
| 2 | User-scoped Replace and Get (`./User/.../Experience/AllowTailoredExperiencesWithDiagnosticData`) | 404 and 404 |
| 3 | `RegisterDeviceWithManagement` again, as SYSTEM (like fleetd), empty UPN and with `jane.doe@acme.example` | `0x8018000A` (MENROLL_E_DEVICE_ALREADY_ENROLLED) both times |
| 3b | The same from Jane's own session (standard user) | `0x80070005` (access denied) both times |
| 5 | Both SID values changed to Jane's (no unenroll), MDM session | LoginStatus `user`. Fleet released the held profile on its next pass and it reached verified. The direct Replace and Get returned 200. Values landed under `PolicyManager\current\<Jane's SID>`; device policies untouched |
| 4 | Jane signed out, new local user Bob signed in, enrollment still bound to Jane | LoginStatus `none`, user-scoped commands 404 |
| 4b | Both SID values changed to Bob's | LoginStatus `user`, Bob's user-scoped command 200 under his SID. Jane's values stayed under hers |
| 6 | Bob signed out, his profile and account deleted while the enrollment was bound to him | 30 s later Windows logged "Delete provider" for Fleet's enrollment (event 839). `IsDeviceRegisteredWithManagement` = 0, the device policy `HidePowerButton` rolled back from 1 to 0. Fleet still shows the host enrolled. Jane's user value stayed behind, orphaned |

**Findings:**
- **One enrollment, one account.** For local accounts, Windows sends user-scoped settings only to the account the enrollment is bound to; anyone else gets 404 and LoginStatus `none`. There's no supported per-user or second enrollment: the API refuses it as already enrolled.
- **The binding can be moved without unenrolling.** Changing two registry values as SYSTEM moved the user channel to another account at once, with no rollback, no new enrollment and nothing for Fleet to resend. Each user's settings are stored under their own SID and stayed when the binding moved on. This isn't a documented or supported mechanism.
- **The bound account is a single point of failure.** Deleting it (account and profile, together) deletes the enrollment and rolls back device policies, and Fleet doesn't notice (it ignores the unenroll alert). That's the #57796 MDM-loss mechanism again, isolated to the bound account. An enrollment left on `defaultuser0` is exposed to anyone deleting that leftover account; not tested on `defaultuser0` itself.
- **Fleet's model is per host.** Fleet marked the user-scoped profile verified for the host. With Bob signed in and bound, Bob didn't have it, and Fleet had no way to tell.
- **Not tested:** whether the rebinding survives a reboot, MDM certificate renewal or a Windows update; whether Jane's stored settings are enforced when she signs back in while the binding is on someone else; two users signed in at once (fast user switching); the stale SID in the two alert tasks.

## Iteration 7: MDM in OOBE, profiles held until the IdP sign-in in the web view (overlays `e2e10` and `e2e11`, hosts 4584 and 4585)

Iteration 6's sign-in with iteration 2's enrollment: Victor wants the MDM enrollment during OOBE and profiles held until the IdP sign-in. Product also asked to hide "Other user" at the password step.

**How it works:**
- **Server side.** A rig script only starts the local IdP and points Fleet's end user authentication at it; the device package's secret stays in hold fleet 67, which has no controls and no setup software. A second rig script runs on the server's host for the run's hardware UUID and stands in for what Fleet doesn't do yet:
  1. When the host enrolls into fleet 67, it records Fleet's end user authentication prompt for its UUID (the `eua_pending:` key Fleet writes when it answers an enroll with `END_USER_AUTH_REQUIRED`). Without it, Fleet's `setup_experience` SSO refuses an enrolled host.
  2. When Fleet's SAML callback links the IdP account to the host, it records that account as the host's end user (`host_emails`, source `mdm_idp_accounts`; Fleet does this only when fleetd enrolls, in `reconcileHostEmailsFromMdmIdpAccountsDB`), moves the host to fleet 66 and clears the prompt.
- **OOBE.** fleetd and MDM enroll as in iterations 2 to 5. The answer file no longer preseeds the locale, so OOBE shows its region and keyboard pages. fleetd doesn't open a browser during OOBE: its fleet doesn't require end user authentication, so the rig's Edge block is gone.
- **Sign-in.** The agent (`hold` mode, now the default) publishes the same page as iteration 6, Fleet's `/mdm/sso?initiator=setup_experience&host_uuid=<SMBIOS UUID>`. After the IdP, it waits for the device API to report the end user, then calls `setup_experience/init` until Fleet reports it enabled (the hold is released), then shows Fleet's setup page. The gate is iteration 5's: setup items, MDM enrollment and the two device profiles.
- **No "Other user".** The credential provider's class is also a credential provider filter (`ICredentialProviderFilter`, registered under `Credential Provider Filters`). At the sign-in screen, outside Windows setup and before the end user's first sign-in, it disallows every other provider, so LogonUI shows only "Set up this computer". The agent unregisters it with the provider after the first sign-in.

**Two runs:**

| Run | Result |
|---|---|
| `e2e10`, host 4584 | Validation. The hold and release worked, and the device profiles were verified at the sign-in screen. The setup experience started 2 minutes after the sign-in instead of at once: Fleet linked the account, but the device API had no end user (Fleet records it only at enrollment), so the agent waited until I added the row by hand. `hold-release.sh` now does it. "Other user" still showed (old provider DLL). Stopped at the password step |
| `e2e11`, host 4585 | Clean, with the filter. The video's run |

**Timeline (`e2e11`):**

| Time (UTC) | What happened |
|---|---|
| 14:11:37 | First boot |
| 14:15:03 | fleetd enrolled into hold fleet 67; `hold-release.sh` recorded the prompt |
| 14:18:22 | Prewarm done (WebView2 and Fleet's bundle, 1 min 8 s) |
| 14:19:45 | OOBE's region page. Jane picked United States at 14:20:30 |
| 14:20:07 | Windows MDM enrolled, as OOBE's `defaultuser0`, in fleet 67 (no profiles) |
| 14:21:27 | Keyboard page, then "Want to add a second keyboard layout?" (Skip at 14:22:05), then the update check |
| 14:25:11 | Windows setup ended; sign-in screen |
| 14:25:44 | Fleet's sign-in page drawn, 33 s later |
| 14:26:34 | Jane submitted the IdP form. Fleet linked the account at 14:26:37, and the host was released to fleet 66 at 14:26:38 |
| 14:26:39 | Setup experience started (5 s after submitting); Fleet's setup page at 14:27:01 |
| 14:28:10 | 7-Zip installed |
| 14:28:13 to 14:28:38 | All three device profiles verified (power button, Cortana, enroll secret), still at the sign-in screen |
| 14:32:42 | Chrome installed; page showed "Configuration complete" |
| 14:32:47 | Browser closed, Ctrl sent. Password fields with only Fleet's tile, no lock screen |
| 14:33:22 | Jane chose a password |
| 14:34:05 | Provider and filter unregistered; hidden setup account deleted at 14:35:15 |
| 14:37:36 | Jane's desktop |
| 14:40:43 | Fleet Desktop's tray menu; My device loaded at 14:43:00 |

**Findings:**
- **The hold-until-sign-in flow works with Fleet's real SSO.** Fleet's `setup_experience` SSO and SAML callback link an IdP account to an already enrolled host unchanged, once the prompt record exists. From submitting the IdP form to the setup experience starting took 5 s (iteration 6: 25 to 30 s, fleetd's retry). Profiles were verified 2 minutes after the sign-in, 5 minutes before the password step.
- **Three server changes would replace the rig script** ([requirements.md](requirements.md#server-work-the-poc-stands-in-for)): let a held, enrolled host start the `setup_experience` SSO; on the callback, record the end user and release the hold; tell fleetd. The first two are a few lines next to existing code (`checkOrbitSetupExperienceSSO`, `bindHostToIdPAccountFromSSO`, `reconcileHostEmailsFromMdmIdpAccountsDB`). How Fleet should hold a host (a hold fleet as here, or a fleet setting that withholds profiles and setup software until the account is linked) is a product decision.
- **The user-scoped profile is back to "Waiting for an end user"**, as in iterations 2 to 5: the OOBE enrollment belongs to `defaultuser0`. Iteration 6 showed that an enrollment made after the first sign-in fixes it; doing both (device enrollment in OOBE, a user enrollment after sign-in) is still untested.
- **The filter hides "Other user" and every other provider.** At the sign-in screen LogonUI enumerated 13 providers, and the filter allowed only Fleet's. It leaves Windows setup and other scenarios alone (CredUI, scenario 5, passed through), and OOBE ran normally. It also closes iteration 1's bypass, where "Other user" let anyone sign in past the gate. The catch: the IT admin's hidden account can't sign in at the console while the gate is up either, so a product needs a break-glass path.
- **OOBE's pages cost nothing.** Without the preseeded locale, OOBE showed region, keyboard and second-keyboard pages and finished normally. No update error page in either run.
- **Fleet Desktop showed "Last fetched Never"** on My device 9 minutes after the first sign-in: osquery hadn't sent details yet during the busy first sign-in (the host also showed offline for a few minutes). Not new, but visible in the video.

## Iteration 6: IdP sign-in in the web view (overlays `e2e7`, `e2e8` and `e2e9`, hosts 4580 to 4582)

The web variant from iteration 5, with the QR code and the faked sign-in replaced by a real IdP sign-in in the view, through Fleet's existing end user authentication for Windows.

**How it works:**
- **Server side.** The local IdP is Fleet's SimpleSAMLphp test image (`fleetdm/docker-idp:simplesamlphp-1.19.0`, as in docker-compose's `saml_idp`) with one user, Jane Doe (`jane.doe`, `jane.doe@acme.example`). Caddy serves it on the dev server's host under `/simplesaml/`, with its admin and test pages blocked. Fleet's end user authentication points at it (the Entra settings were saved and restored afterwards). Fleet 66 requires end user authentication, and the enroll secret baked into the device's fleetd package moved there from hold fleet 67.
- **Fleet holds the device, not a hold fleet.** fleetd installs during OOBE as before, but Fleet answers every enroll attempt with `END_USER_AUTH_REQUIRED` (every 30 s), so the device doesn't exist in Fleet until the end user signs in.
- **Sign-in page.** At the sign-in screen the agent publishes Fleet's own page, `/mdm/sso?initiator=setup_experience&host_uuid=<SMBIOS UUID>` ("Authentication required", Sign in). It's what orbit would open in a browser on a signed-in desktop. The view shows it, then the IdP's login form.
- **After the IdP.** Fleet's SAML callback links the IdP account to the device's hardware UUID. The view swaps Fleet's "You may now close this window" for its own "You're signed in" page. On its next retry fleetd enrolls into fleet 66 and starts Fleet's setup experience itself. The agent reads the account from Fleet's device API and shows Fleet's setup page as in iteration 5.
- **No lock screen.** When the view closes, the broker (SYSTEM, on the sign-in desktop) sends one Ctrl key press. LogonUI lifts its lock screen, and the end user sees the password fields with the cursor in the first one.
- **MDM after the first sign-in.** fleetd tries Windows MDM enrollment as soon as it enrolls, and Windows refuses while nobody is signed in. Once the end user is signed in, the enrollment goes through, bound to her account, and Fleet's profiles follow.

**Three runs:**

| Run | Change | Result |
|---|---|---|
| `e2e7`, host 4580 | First run | The flow worked, but setup stalled for 25 minutes. Without a GPU, WebView2 renders in software and, with DWM, kept the 4 vCPUs at 100%. osquery's worker then took over a minute to start, longer than orbit allows, so orbit restarted in a loop and the 7-Zip install waited. The agent's own orbit restart (meant to skip orbit's 30 s retry) made it worse. Recovered by hand: WebView2 to idle priority, orbit killed |
| `e2e8`, host 4581 | The view's job runs below normal priority; no orbit restart; hardware UUID from the SMBIOS table instead of PowerShell (37 s at the busy sign-in screen) | Setup ran cleanly, 7 min 50 s from the IdP sign-in to the password step. But the prewarm, now below normal priority during busy OOBE, timed out creating WebView2 (`0x800705B4`), so Fleet's page appeared 1 min 41 s after the sign-in screen |
| `e2e9`, host 4582 | Below normal priority only at the sign-in screen, not for the prewarm | Clean. The video's run |

**Timeline (`e2e9`):**

| Time (UTC) | What happened |
|---|---|
| 04:18:46 | First boot |
| 04:21:56 | fleetd's first enroll attempt: `END_USER_AUTH_REQUIRED`. It retries every 30 s |
| 04:24:55 | fleetd opened the sign-in page in Edge, as OOBE's `defaultuser0`; the rig's stub logged and dropped it. Again at 04:29:45 |
| 04:25:15 | Prewarm done: WebView2 started in 44 s, and Fleet's `/login` loaded once so its bundle is cached |
| 04:27:10 | OOBE showed "Something went wrong" (OOBEZDP); skipped by hand at 04:31:06 |
| 04:31:25 | Windows setup ended; sign-in screen |
| 04:31:59 | **Fleet's sign-in page drawn, 34 s later** (WebView2 started in 18 s at below normal priority) |
| 04:32:27 | Jane clicked Sign in; the IdP's login form loaded in 4 s |
| 04:32:49 | Jane submitted. At 04:32:51 Fleet linked `jane.doe@acme.example` to the device and the view showed "You're signed in" |
| 04:33:14 | fleetd enrolled into fleet 66 (its next retry, 23 s later) and started the setup experience. osquery enrolled at 04:33:35 |
| 04:33:44 | Fleet's setup page rendered |
| 04:34:33 | 7-Zip installed |
| 04:38:33 | Chrome installed |
| 04:38:35 | Page showed "Configuration complete" |
| 04:38:41 | Browser closed, grants revoked, Ctrl sent. Password fields shown, no lock screen |
| 04:39:10 | Jane chose a password |
| 04:42:05 | Jane's desktop |
| 04:42:55 | MDM enrollment request (fleetd's call returned at 04:46:46); first MDM session at 04:47:29 |
| 04:48:25 | All four profiles verified, the user-scoped one under Jane's SID |
| 04:47:36 to 04:51:35 | fleetd restarted after an osquery extension ping timed out during the busy first sign-in; Fleet Desktop came back with it |
| 04:53:12 | Fleet Desktop's My device |

**Findings:**
- **Fleet's Windows end user authentication works on the sign-in screen as is.** Every server step is the product's: `END_USER_AUTH_REQUIRED`, the `setup_experience` SSO page, SAML with the IdP, the callback that links the account to the hardware UUID, enrollment into the fleet and the setup experience. There's no hold fleet, no host transfer and no faked identity. From submitting the IdP form to Fleet's callback took 1 to 2 s.
- **But MDM moves to after the first sign-in.** fleetd can't enroll until the IdP sign-in, and Windows refuses programmatic MDM enrollment while nobody is signed in (`0x80070525`, every 30 s at the sign-in screen). MDM enrolled 4 minutes after the password and the profiles were verified 9 minutes after it. So the hard gate covers software and scripts but not profiles. Start still showed the power button: that policy arrived after Start had loaded.
  - **Upside: user-scoped profiles now reach the end user.** The enrollment belongs to Jane, and the user-scoped profile landed under her SID in all three runs. In iterations 2 to 5 it never did, because the OOBE enrollment belonged to `defaultuser0`. This settles the README's open question about an MDM step in the end user's session.
  - **To gate profiles too,** MDM has to enroll before the IdP sign-in (during OOBE, as in iterations 2 to 5), and Fleet would need a new flow that links an IdP account to an already enrolled host. The `setup_experience` SSO only accepts devices fleetd just reported as blocked, and My device's SSO (`fleet_desktop`) starts a session without linking the account.
- **fleetd opens its own browser during OOBE.** With end user authentication required, fleetd opens the sign-in page in the console user's browser and reopens it every 5 minutes. During OOBE that's Edge, as `defaultuser0`, over OOBE (twice in each run; the rig blocks `msedge.exe` with an Image File Execution Options stub, until "ready"). A product needs fleetd to leave that prompt to the sign-in screen. At the sign-in screen the browser can't open (no user), and fleetd's retry then backs off up to 160 s; the sign-ins here came within 2 minutes, before that.
- **fleetd's 30 s retry is the sign-in latency.** fleetd enrolled 23 to 30 s after the IdP callback. Restarting it to skip the wait (`e2e7`) was worse: the restart took a minute and left osquery unable to start. A product fleetd would retry as soon as the sign-in screen tells it.
- **The view has to yield the CPU.** On this VM (no GPU) the page's spinners and the dev bundle's polling kept 4 vCPUs busy at normal priority and starved setup itself (`e2e7`). The broker's job now sets below normal priority, which isn't a UI restriction, so the renderers run fine. It's not set for the prewarm, which then timed out (`e2e8`). The cost: WebView2 took 18 s to start at the sign-in screen against 3.7 s at normal priority (`e2e7`). Real hardware renders with the GPU, and the production bundle is smaller.
- **The lock screen is solved.** One Ctrl key press, sent with `SendInput` by a SYSTEM process on the sign-in desktop, lifts LogonUI's lock screen and types nothing (Shift doesn't lift it). UIPI allows it, since both run as SYSTEM. The view itself can't do this: its desktop access has no journaling right.
- **Typing works.** The IdP form needed Backspace, Delete, Home, End, Shift, Caps Lock and Esc in the view's key filter. Ctrl and Alt combinations, so paste, stay blocked. Edge's show-password button appears in password fields.
- **Links and origins.** Fleet's sign-in page links to fleetdm.com ("Why am I seeing this?"); the view blocked the new window. The test IdP shares Fleet's origin, so the navigation allowlist didn't change. A real IdP (Okta, Entra) lives on its own origins, may hand off to a federated one, and offers help and password-reset links. The allowlist would come from Fleet's IdP settings, and those links need a decision.
- **Identity from Fleet's device API.** Without SCIM, the device API returns only the IdP username (the email), so the agent derives "Jane Doe" from `jane.doe@acme.example`. Fleet stores the IdP full name but doesn't return it there.
- **The OOBE update error came back** in `e2e9` (and `e2e6`): 2 of the last 5 runs. In `e2e9` the prewarm finished before OOBE's update check, so the prewarm isn't the cause.
- **PowerShell is slow at the sign-in screen right after OOBE:** 40 to 50 s to start, and 37 s for a `Get-CimInstance` call. The agent now reads the SMBIOS UUID from the firmware table, and the rig reads guest logs with plain `cmd` through the guest agent.

## Iteration 5: Fleet's web setup page on the sign-in screen (overlays `e2e5` and `e2e6`, hosts 4578 and 4579)

The POC the WebView2 spike pointed to. A dedicated low-privilege account runs WebView2 on the sign-in screen and shows Fleet's existing setup page, `/device/<token>?setup_only=1`, live from the server. Code: [web/](web/) (`ztweb`; how it's built and why each grant exists: [web/README.md](web/README.md)). The agent still uses the native window when `ztweb.exe` isn't on the device.

**How it works:**
- **Hidden account.** `fleetsetup` is a member of Users and hidden from the sign-in screen. Its password is random, regenerated at every logon and never stored. It has batch logon only, so it can't sign in at the console, over RDP or over the network. The agent creates the account and its profile during OOBE (5 s) and deletes both after the end user's first sign-in.
- **Broker.** A SYSTEM process in the console session logs the account on. It gives that one logon session (its logon SID, not the account) the minimum WebView2 needs on three objects: the window station, the sign-in desktop (no hooks, journaling or desktop switching) and the session's named-object directory. It runs the view in a kill-on-close job and revokes the grants when the agent leaves the setup phases.
- **View.** WebView2, full screen and topmost. The sign-in step is a local page with the QR code ([web/ui/signin.html](web/ui/signin.html)), since Fleet has no page for it. After the IdP sign-in it's Fleet's device page.
- **Fleet's real setup experience.** After the fake sign-in moves the host out of the hold fleet, the agent calls orbit's `setup_experience/init`, as orbit would after an IdP sign-in. Fleet queues fleet 66's setup software (7-Zip and Chrome; "install during setup" turned on for this iteration), and the page's own polling advances the queue. The agent gates "ready" on Fleet's status and the profile checks, waits until the page says "Configuration complete", then closes the browser before the password fields appear.
- **Lockdown.** Navigation is limited to the Fleet server and the local sign-in page. New windows, downloads and permission requests are refused. DevTools, the context menu, browser shortcuts, zoom and script dialogs are off, and Ctrl and Alt combinations and function keys are dropped. A script that runs before the page disables printing and file pickers, since both open file dialogs. Requests to close the window are ignored.

**Timeline (`e2e6`, with prewarm):**

| Time (UTC) | What happened |
|---|---|
| 00:26:33 | First boot |
| 00:30:09 | fleetd enrolled into the hold fleet (host 4579) |
| 00:32:14 | Agent created the hidden account and its profile (4.9 s) |
| 00:32:15 | Prewarm: the view ran once on an invisible desktop. WebView2 took 44 s to start; the sign-in page rendered at 57 s |
| 00:35:38 | OOBE showed "Something went wrong" (OOBEZDP); skipped by hand at 00:41:40 |
| 00:42:22 | Windows setup ended; lock screen drawn |
| 00:42:36 | **Sign-in page drawn, 14 s later** (WebView2 ready in 12.9 s) |
| 00:53:35 | Fake sign-in; Fleet's setup experience started (7-Zip running at 00:53:39) |
| 00:54:02 | Fleet's setup page rendered, 26 s after the navigation. The dev server sends a 19 MB unminified bundle |
| 00:54:11 | Lockdown demo: the Info modal's "Read about transparency" link (new window blocked), Ctrl+N, F12, Ctrl+P, Ctrl+O, Alt+F4, F1 (dropped), right-click (no menu) |
| 00:55:25 | 7-Zip installed |
| 01:01:40 | Chrome installed |
| 01:01:44 | Page showed "Configuration complete" |
| 01:01:48 | Browser closed, grants revoked, password fields revealed (within 0.2 s) |
| 01:02:49 | Jane chose a password |
| 01:03:26 | Hidden account and profile deleted |

**Findings:**
- **It works, with three grants that are needed together at the sign-in screen, before anyone has signed in:**
  - **No separate desktop.** `SwitchDesktop` fails, without an error code, while the sign-in screen is up, because Windows locks the window station. The browser has to draw on the sign-in desktop itself, as GCPW does.
  - **Window station.** It needs `WINSTA_EXITWINDOWS`, or user32 fails to initialize in the process ("A dynamic link library initialization routine failed").
  - **Named objects.** Until a user signs in, only SYSTEM can create named objects in the session (`\Sessions\N\BaseNamedObjects`), so Chromium aborts ("Failed to create a ProcessSingleton"; `CreateMutex` gets access denied). This, not the desktop, is why the spike's signed-in user got nothing on the sign-in desktop.
  - **No UI restrictions on the job.** Any one of them makes WebView2's renderers exit. Chromium's sandbox already puts each renderer in its own fully restricted job.
- **Speed: 66 s cold, 14 s prewarmed, 3 s native.** On `e2e5` (no prewarm) WebView2 took 55 s to start on first boot, and the sign-in page appeared 66 s after the lock screen. Running the view once during OOBE moved that cost into OOBE. At the sign-in screen it then took 13 s, because the machine is busy right after OOBE; on a warm machine it's under 2 s.
- **Close on the page's signal.** On `e2e5` the agent closed the window 5 s after Fleet reported done, while the page, which polls every 5 s, still showed Chrome as Installing. `e2e6` waited for the page to say "Configuration complete" (4 s).
- **The OOBE update error came back once.** `e2e6` showed OOBEZDP despite the Windows Update block; `e2e5` and iterations 3 and 4 didn't. `e2e6` is the run where the prewarm started WebView2 during OOBE. That's one sample with nothing in the Panther logs, so the cause is open.
- **Fleet's page has an external link** ("Read about transparency" in the Info modal). The view blocks it; a page shown before sign-in shouldn't offer it.
- **What a compromised browser could still do.** It runs as an unprivileged account with network access, on the sign-in desktop. It can't set hooks, read the clipboard or the screen, and UIPI stops it from sending input to LogonUI. It can draw windows on the sign-in desktop, so it could imitate a Windows prompt until the job closes, which happens before the password fields appear. The native window has none of this attack surface.
- Unchanged from iteration 4: the lock screen comes back when the window closes, and later sign-ins use the normal password tile.

## Iteration 4: native window, Retry, Fleet Desktop (overlay `e2e4`, host 4577)

Same hold design, on a fresh first boot.

**Changes:**
- **Native window.** [window/main.go](window/main.go) replaces the PowerShell window: Go, Win32 and GDI+, no .NET. It follows Fleet's `SettingUpYourDevice` page: white card, "Setting up your device..." and its message, a Process/Status table with "Install **7-Zip**" / "Run **setup-device.ps1**", Fleet's status icons and labels (Installing, Installed, Running, Ran, Failed), the Fleet logo and Inter. Assets and their sources: [window/ui/](window/ui/).
- **Retry button.** A failed row shows the error and a Retry button (Fleet's page has none today, so this is new design). The window's only input: a click (or Enter) writes `retry-requested.txt`, and it never starts anything. A rig script stands in for the server and has Fleet re-run the script. The script is rigged to fail on its first run.
- **Google Chrome** (Fleet-maintained app, title 718) added to fleet 66 next to 7-Zip.
- **Fleet Desktop at the end:** tray icon, My device, Controls (profiles verified) and Software (7-Zip). The Edge first-run pages were hidden by a rig-only policy.

| Time (UTC) | What happened |
|---|---|
| 20:49:47 | First boot |
| 20:53:01 | fleetd enrolled into the hold fleet (host 4577) |
| 21:01:41 | Windows setup ended at the sign-in screen (lock screen drawn) |
| 21:01:44 | **QR screen drawn, 3 s later** (agent launch at 21:01:42). Iteration 3's PowerShell window took 63 s |
| 21:04:51 | Fake sign-in: hold released, two installs and the script queued |
| 21:05:05 | Script failed; the window showed the error and Retry |
| 21:05:32 | **Retry clicked on the sign-in screen**; the click reached the SYSTEM window. Fleet queued the rerun at 21:05:41 |
| 21:05:49 | 7-Zip installed |
| 21:09:58 | Chrome installed |
| 21:10:36 | Script rerun succeeded. It waited for Chrome: orbit runs scripts and installs one at a time |
| 21:10:45 | Ready. Lock screen, then the tile |
| 21:11:19 | Password chosen, signed in |
| 21:14:35 | Start without the power button |
| 21:25:39 to 21:27:28 | Fleet Desktop, My device: profiles verified (user-scoped one still waiting), 7-Zip installed |

**Findings:**
- **A native window draws in about a second;** the remaining gap is detection.
- **Mouse input works for a SYSTEM window on the sign-in desktop** (hover, pressed state, hand cursor, click). Keyboard Enter is wired but wasn't tested.
- **A retry can wait minutes behind an install,** because the device runs Fleet's scripts and installs one at a time. The UI should say "Waiting" or "Queued" rather than "Running" until the item actually starts.
- **Later sign-ins use the normal Windows password tile.** After sign-out, the plugin was gone and Windows showed Jane's own tile.

## WebView2 spike: Fleet's web setup page on the sign-in screen

Question: can the existing web page (`/device/<token>?setup_only=1`, the same page the temporary-account kiosk shows) run on the sign-in screen, display-only, instead of a native copy? Spike: [spike/webview2/main.go](spike/webview2/main.go), WebView2 runtime 158.0.4370.45, same device.

| Account and desktop | Result |
|---|---|
| SYSTEM on the sign-in desktop (`winsta0\Winlogon`) | **Fails.** Creating the WebView2 controller returns `0x80080005` (server execution failed); the browser process never starts, also with `--no-sandbox` |
| SYSTEM on the normal desktop | Same failure, so the cause is the SYSTEM account, not the desktop |
| Signed-in user (Jane) on her desktop | **Works.** WebView2 ready in 5.1 s on a cold start, page loaded at 11.5 s, Fleet's setup component rendered |
| Signed-in user on the sign-in desktop (locked) | **Nothing runs.** No log, no window: ordinary accounts have no access to that desktop |

**Conclusion:** not with a small change. The only account that can draw on the sign-in screen is the one WebView2 refuses to run as. The remaining routes are bigger and weaken a security boundary or add one:
- a dedicated low-privilege account plus a separate desktop the agent switches to. GCPW runs its sign-in Chrome under a hidden low-privilege account; how it gets onto the sign-in screen wasn't checked here;
- or granting a low-privilege account access to the sign-in desktop, which we shouldn't do.

Either one runs a browser before anyone signs in, with the risks in the README. **Recommendation:** keep the native window for the sign-in screen, and reuse the web page where it already works: the Fleet screen in the user's session after sign-in.

**Update (iteration 5):** the second route works, with the grants limited to the browser's own logon session. The user's failure above came from the session's named-object directory, not the desktop. See [iteration 5](#iteration-5-fleets-web-setup-page-on-the-sign-in-screen-overlays-e2e5-and-e2e6-hosts-4578-and-4579).

## Iteration 3: clean recording run (overlay `e2e3`, host 4576)

A rerun of iteration 2 to record a video without the rig's error pages and with the fixed agent. Same hold design, same fleets.

**Changes from iteration 2:**
- **No OOBE pages.** The answer file now sets `Microsoft-Windows-International-Core` (en-US language and keyboard), so OOBE skips the region and keyboard pages. Nothing is clicked between first boot and the logon screen.
- **No zero-day update.** In iteration 2, OOBE's zero-day update step found a real update (KB5135000), showed "Something went wrong, OOBEZDP" while downloading it for 5 minutes, and failed to install it after OOBE moved on (`Panther\UnattendGC\setupact.log`: `Found unexpected OperationResultCode after WU ZDP Install [4]`). The OOBEKEYBOARD error came just before that, after the region page. For this run only, the test machine's hosts file blocked Windows Update. OOBE then showed "Checking for updates" for 4.5 minutes and moved on with no error page. Real devices with an older image will hit this step and may install an update or reboot during OOBE.
- **The fixed agent** (it checks whether `defaultuser0` is disabled, not whether it exists).

| Time (UTC) | What happened |
|---|---|
| 19:03 | First boot of the generalized image |
| 19:06:48 | fleetd enrolled into the hold fleet (host 4576) |
| 19:11:26 to 19:15:58 | OOBE "Checking for updates" (Windows Update blocked), no error page |
| 19:16:03 | **The agent detected the logon screen and launched the progress window**, 4 s before the lock screen drew (19:16:07). MDM was already enrolled |
| 19:17:06 to 19:17:13 | **The window drew, 63 s after its process started.** This is PowerShell loading WinForms on a fresh machine's first boot, not detection |
| 19:19:11 | Fake sign-in: host moved to fleet 66, script and install queued |
| 19:19:54 | Both device policies applied, setup script ran |
| 19:20:02 | 7-Zip installed |
| 19:20:05 | **Ready, 54 s after the sign-in.** The window closed and the lock screen came back |
| 19:21:15 | Password chosen in the tile, `jane.doe` created and signed in on the first try |
| 19:22:01 | Plugin unregistered |
| 19:23:23 | Desktop. Start has no power button. Fleet shows both device profiles verified and the user-scoped profile still pending ("Waiting for an end user to sign in"), as in iteration 2 |

**What this adds:**
- **Detecting the logon screen is fast.** The agent saw it before the lock screen finished drawing.
- **The QR code was still about a minute late, because of the POC's window.** A product window needs to be native code that draws within a second of the logon screen. The plan already called for native code for security reasons; this is a second reason.
- **The rig's guest agent stopped again after the specialize reboot.** It was restarted with a Fleet script (`sc.exe start qemu-ga`), which needs no clicks on the device.

## Iteration 2: hold until IdP sign-in (overlay `e2e2`, host 4575)

The server-side hold was emulated with two fleets. The host enrolled into "ZT hold 58692" (fleet 67), which has no controls. The fake sign-in moved it to fleet 66 and queued a script and a 7-Zip install. Every setup step checked a real signal. Plan: [plan.md](plan.md#iteration-2-enroll-during-oobe-hold-every-control-until-the-idp-sign-in).

| Time (UTC) | What happened |
|---|---|
| 22:45 to 22:49 | Specialize: fleetd installed from the copied .ppkg and enrolled into the hold fleet. The agent was registered as a service |
| by 23:18 | **MDM enrolled during OOBE** (bound to `defaultuser0`, RID 1001). OOBE threw "Something went wrong" pages on this run (OOBEKEYBOARD, then OOBEZDP; rig network) and continued after Skip |
| 23:32:57 | OOBE ended at the lock screen with nobody signed in |
| 23:38:02 | Progress window with the QR code. This came about 5 minutes late, because the agent's "OOBE finished" check was fixed and the agent restarted mid-run; the video cuts the gap |
| 23:38:30 | **Held state confirmed.** Fleet showed host 4575 in fleet 67, MDM On, with only Fleet's built-in fleetd profile. The device had none of fleet 66's policies, and 7-Zip wasn't installed |
| 23:38:51 | Fake sign-in: identity dropped, host moved to fleet 66, script and install queued |
| 23:39:19 | Both device policies applied at the logon screen, with nobody signed in (DMEDP 813: AllowCortana, HidePowerButton) |
| 23:39:20 | Setup script ran (orbit, SYSTEM) |
| 23:39:40 | 7-Zip installed (orbit, SYSTEM) |
| 23:39:42 | **Ready, 51 s after the sign-in.** The window closed and the tile asked for a password |
| 23:40:30 to 23:42 | Password chosen, `jane.doe` created and signed in. Windows first sign-in, then the desktop. Start has no power button |
| after 23:42 | Fleet shows both device profiles **verified**. The user-scoped profile stays **pending**: "Waiting for an end user to sign in" (still true at 23:50) |

**User-scoped profiles don't reach the end user with this design.**
- **What we observed.** Fleet only delivers a Windows user-scoped profile when the device's `com.microsoft/MDM/LoginStatus` alert reports `user`, meaning the enrollment's own user is signed in. This device reported `none` at 23:39, with nobody signed in. After Jane signed in, about 15 machine-mode MDM sessions reached Fleet (scheduled syncs and the enrollment's own tasks, result 0), but the recorded status never changed. Nothing landed under her SID in `PolicyManager\current`.
- **The likely cause.** The enrollment belongs to `defaultuser0`, which made it during OOBE, so Windows doesn't treat Jane as its user.
- **Consequence for the product.** The design needs an MDM step in the end user's own session after sign-in. That could be a user enrollment, or re-binding the device enrollment, as the README's open question anticipated. Alternatively, Fleet accepts that user-scoped profiles don't apply to these devices. The Run H2 result on deleting the enrolling account still applies: never delete the account the enrollment is bound to.

**Other iteration 2 findings:**
- **The device side of the hold-and-release design works with no Fleet changes.** Only the hold itself was emulated. A host can sit enrolled with no controls, and the controls release at the logon screen within a minute. Moving the host between fleets also re-sent Fleet's enroll-secret ADMX, which failed harmlessly with `0x82aa0002` (already exists).
- **"OOBE finished" detection needed two fixes:**
  - At boot, the console session is briefly empty with LogonUI running before `defaultuser0` signs in.
  - OOBE disables `defaultuser0` at the end rather than deleting it.

  The agent now waits for the OOBE flags to clear, for `defaultuser0` to be disabled, and for an empty console session with LogonUI running.
- **The `DeviceEnroller /o <id> /c` sync nudge seemed to work while nobody was signed in,** but didn't produce visible sessions after sign-in. The enrollment's scheduled sync tasks did.
- **The rig's guest agent stopped again after the OOBE reboot.** It was restarted from Shift+F10, which the video cuts. The run also exposed that the host's disk names can swap after an Azure restart: use `/dev/disk/azure/data/by-lun/0` for the base disk.

## End-to-end run, iteration 1 (overlay `e2e`, host 4574 in fleet 66)

| Time (UTC) | What happened | Screenshot |
|---|---|---|
| 21:26 to 21:28 | Specialize: the .ppkg copied into `ProgramData\Microsoft\Provisioning` installed fleetd as SYSTEM; `zt-setup.cmd` installed and registered the plugin and hid the IT admin account | |
| 21:30 | OOBE starts as `defaultuser0`. orbit enrolls | |
| by 21:36 | **Windows MDM enrolled inside OOBE**, bound to `defaultuser0` (RID 1001), state 1 | |
| 21:33 to 21:49 | Region, keyboard, second keyboard, then the OOBEZDP "Something went wrong" page (rig network; Skip continues, as in Run H2). The wait was mostly the rig and our clicking | |
| 21:49:19 | **OOBE ended at the lock screen, nobody signed in.** The agent detected it and launched the progress window on `winsta0\Winlogon` | |
| 21:49 | Full-screen Fleet window: "Scan the code with your phone" | |
| 21:50:14 | Stub identity dropped (fake sign-in). Steps run: Connect to Fleet, device management (both real), four simulated installs | |
| 21:50:53 | Setup ready. The window closed. The tile showed "Welcome, Jane Doe. Choose a password" | |
| 21:51 | Password chosen in the tile. The plugin created `jane.doe` ("Jane Doe", standard user) and Windows signed her in (status 0x0). One Windows first sign-in | |
| 21:52:07 | The agent saw Jane's session and unregistered the plugin | |
| 21:56 | MDM sync triggered as Jane reached Fleet (enrollment row updated 10 s later). Fleet shows host 4574 **MDM On (manual)**. Enrollment unchanged: state 1, 12 EnterpriseMgmt tasks | |

## What this proves

1. **OOBE can end at the logon screen without auto-logon** when the answer file creates a local admin and hides the account pages. This was the plugin design's main open question.
2. **A SYSTEM process can show a window on the logon screen.** Launched into the console session on `winsta0\Winlogon`, a TopMost WinForms window stays above both the lock screen and the sign-in UI. That contrasts with OOBE, where nothing from SYSTEM could show.
3. **The plugin can be written in Rust and built on Linux.**
   - `windows` crate 0.62, target `x86_64-pc-windows-gnu`.
   - A 1.2 MB DLL that imports only system DLLs.
   - It compiled and loaded on the first try, and LogonUI stayed stable across about ten reboots and sign-outs.
4. **The gate works live.** A thread timer on LogonUI's UI thread (`SetTimer` with no window) re-reads the state each second. It updates the status text and reveals the password fields without a reboot or tile refresh.
5. **The plugin can create the account and sign in.** It calls `NetUserAdd`, then hands Windows a packed `KERB_INTERACTIVE_UNLOCK_LOGON` for the Negotiate package. Error text shows natively.
6. **MDM survives the handoff.** The enrollment made in OOBE (bound to `defaultuser0`) outlived both OOBE deleting `defaultuser0` and the new account's first sign-in. Nothing is deleted at the end, unlike the temporary-account POC's teardown (Run H2).

## Findings to carry into a product design

- **The lock screen reappears under the progress window.** When the window closes, users see the clock screen and must click or press a key to reach the tile. Solved in iteration 6: a SYSTEM process on the sign-in desktop sends one Ctrl key press when the window closes.
- **"Other user" bypasses the gate.** Windows adds an "Other user" tile, so anyone who knows a local account's credentials can sign in during setup. That includes the hidden IT admin, which is also the recovery path. A credential provider filter could hide other providers until setup is done, with an explicit IT override.
- **The state channel must be locked down.** The plugin trusts `state.json` in `ProgramData`, so anyone who can write it could open the gate or choose the account name. A product needs a channel only SYSTEM can write, such as a pipe to orbit with an ACL.
- **The window process must not be able to start anything.** In the spike, a PowerShell console appeared on the logon screen as SYSTEM: a full compromise for whoever holds the device. Product requirements:
  - a native, non-interactive window executable;
  - no console;
  - no child processes;
  - no file dialogs or links.
- **The progress window must draw immediately.** The POC's PowerShell window took 63 s to draw on first boot (iteration 3), although the agent launched it 4 s before the lock screen appeared. Use a native window, and consider starting it before OOBE ends so it's ready.
- **OOBE's zero-day update step is visible to end users.** It can show "Something went wrong, OOBEZDP" (Skip continues) or install an update and reboot. Setup guides should say so.
- **Detecting "OOBE finished" needs care.** `OOBEInProgress` and `SystemSetupInProgress` clear while OOBE's `defaultuser0` session is still active. The agent also waits for an empty console session with LogonUI running.
- **Task Scheduler is unavailable during specialize.** `schtasks /create` failed with "The network address is invalid", and the task was created later through the guest agent. A product doesn't need a task: orbit already runs as a service installed by the MSI.
- **Typing during a LogonUI refresh loses keystrokes.** In the first test, LogonUI recreated the credential (lock screen timeout) while keys arrived, so the passwords didn't match. Users would just retype, but it's worth knowing for automated testing.
- **Error messages need translating.** A password rejected by local policy surfaces as raw text such as "NetUserAdd failed: 2245". A product should map these to friendly messages.
- **Untouched here:** sealed OEM devices (they need a bootstrap logon to install fleetd), ARM64, code signing, reboots mid-setup, accessibility, multiple monitors, and other vendors' credential providers.

## Effort, for calibration

The whole POC took one working session: plan, Rust toolchain, spike, plugin, agent, window and the end-to-end run. The plugin is about 400 lines of Rust, the agent about 300 lines of Go, the window about 90 lines of PowerShell. That beat the one-to-two-week estimate, because the rig and the fleetd install path already existed and the IdP was faked. Productizing is still the large part: every item in the previous section, plus the real QR sign-in and orbit integration.

## Files

| Path | What |
|---|---|
| [cp/](cp/) | Rust credential provider (`cargo build --release --target x86_64-pc-windows-gnu`) |
| [agent/main.go](agent/main.go) | Stand-in agent (`GOOS=windows go build`) |
| [window/progress.ps1](window/progress.ps1) | Read-only progress window |
| [spike/launch.go](spike/launch.go) | Launcher used for the window-visibility spike (`ZT_DESKTOP=winsta0\Winlogon`) |
| [web/](web/) | Iterations 5 to 7: `ztweb`, the hidden-account broker and the locked-down WebView2 view |
| [requirements.md](requirements.md) | Requirements for the production version, collected from the iterations |
| [window/main.go](window/main.go) | Iteration 4: native progress window |
