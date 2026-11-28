# Windows zero-touch without Autopilot: research for #58692

Research for [#58692](https://github.com/fleetdm/fleet/issues/58692) ("Fleet in Windows OOBE or imageless zero-touch"), which supports story [#57796](https://github.com/fleetdm/fleet/issues/57796) and the POC in PR #57617. Desk research is backed by live runs on Windows 11 Pro 25H2 (build 26200.9974) under QEMU. The runs emulate an OEM-shipped device by dropping files offline, and observe OOBE with screenshots and a SYSTEM agent.

| File | What's in it |
|---|---|
| [oobe-presence.md](oobe-presence.md) | Condition of satisfaction 1: can Fleet's setup experience live inside OOBE |
| [imageless.md](imageless.md) | Condition of satisfaction 2: can a .ppkg or script replace the Fleet-built image |
| [experiments.md](experiments.md) | Test setup, run-by-run observations, what wasn't tested |
| [production-flow.md](production-flow.md) | Short version of the production flow for product and customers: what IT needs (including Fleet's managed local admin), what the end user sees |
| [production-design.md](production-design.md) | Engineering detail behind the production flow: each step on the device, why the MDM enrollment moves to the managed local admin, what replaces the POC, open decisions |
| [user-scoped-profiles.md](user-scoped-profiles.md) | Design for user-scoped profiles on multi-user devices: how Windows behaves, Entra vs fleetd enrollments, options and recommendation |
| [user-scope-research.md](user-scope-research.md) | How Microsoft, Workspace ONE, other MDMs and Apple handle user-scoped settings on multi-user devices, and what it means for our options |
| [logon-plugin-poc/](logon-plugin-poc/) | Flow C proof of concept: Rust logon-screen plugin, stand-in agent, progress window, [results](logon-plugin-poc/results.md) |

## Answers

### 1. Fleet inside OOBE: no, not without Entra ID

- **The ESP is Microsoft's, and only for Entra join, Autopilot or co-management.** Even there it shows Microsoft's progress UI with counts, never Fleet's own page, so the mockup in #58692 can't be built on the ESP.
- **No supported OOBE extension point can host third-party UI or make OOBE wait.** That covers oobe.xml, the unattend OOBE settings, .ppkg commands, specialize commands and `SetupComplete.cmd`.
- **The unsupported route fails too.** Live on 25H2: windows that fleetd starts in the OOBE session, as `defaultuser0` or as SYSTEM, even TopMost, stay behind the OOBE card. Only what OOBE launches itself (Shift+F10) comes to the front.
- **No competitor gets UI into OOBE without Entra either.** They use the same auto-logged-on staging account as the POC (Workspace ONE, MDT), or the normal desktop.
- **What does work during OOBE is headless.** With fleetd already on the device:
  - orbit enrolls during OOBE;
  - **Windows MDM enrollment succeeds inside OOBE**;
  - profiles start arriving before any real account exists.

So the temporary-account kiosk remains the right architecture for 5.2. Cheap, supported ways to make the handoff less visible are in [oobe-presence.md section 6](oobe-presence.md#6-making-the-pocs-handoff-less-visible-cheap-supported):

- Shell Launcher instead of hiding Explorer;
- no first-logon animation;
- an OOBE-styled kiosk page;
- optionally, one-shot auto-logon into the new account.

A logon-screen plugin (a Windows credential provider) is the only shipping pattern that removes the temporary account entirely (GCPW, JumpCloud). It's also the only route to #57799's password sync, though not enough on its own. It's a separate, larger project. The trade-offs are in [Logon-screen plugin vs temporary account](#logon-screen-plugin-vs-temporary-account).

### 2. No Fleet-built image: yes

A POC-style **unattend.xml** plus the **fleetd MSI**, copied onto the OEM's own image, reproduces the POC's starting state. An optional **.ppkg** makes fleetd start earlier. Live, offline file copy only, no image build:

- **Answer file.** Copied into `C:\Windows\Panther\unattend.xml`, it was honored on both device states we emulated:
  - OOBE showed only region and keyboard;
  - account and privacy pages stayed hidden;
  - `fleet-provision` auto-logged on.
- **Generalized image** (first boot runs specialize): a .ppkg **copied** into `C:\ProgramData\Microsoft\Provisioning` or `C:\Windows\Provisioning\Packages` ran as SYSTEM during specialize, unsigned and with no prompt. fleetd was running at the first OOBE page.
- **Sealed device** (specialized, resealed with `sysprep /oobe`): those folders are ignored. A `FirstLogonCommands` entry in the same answer file installed fleetd at the temporary account's first logon, and fleetd enrolled.
- **`C:\Recovery\Customizations`** via plain copy was ignored in both states. The documented `DISM /Add-ProvisioningPackage` route is untested.

**Recommended artifact set:**

- one answer file that includes the `FirstLogonCommands` fallback;
- the fleetd MSI;
- a .ppkg in `ProgramData\Microsoft\Provisioning`.

That covers both device states, keeps the OEM's drivers, recovery setup and current Windows build, and avoids the custom-image licensing question.

Someone who handles the box still applies the files:

- an OEM factory service (Workspace ONE's Dell Drop Ship Offline is the precedent: a .ppkg plus unattend.xml);
- a reseller;
- IT, with a WinPE USB script.

That's a two-file copy instead of an image swap.

## Found along the way: likely cause of #57796's "MDM lost after setup"

Windows binds a programmatic MDM enrollment to the user session it was made in. In Run H2:

1. fleetd was installed at first logon and enrolled from the `fleet-provision` session.
2. The enrollment was stamped with `fleet-provision`'s SID.
3. Deleting that account and its profile, as the POC's teardown does, made Windows **delete the enrollment**: DMEDP 839 "Delete provider", all EnterpriseMgmt tasks gone.
4. Fleet kept showing MDM "On". The unenroll alert it received was ignored.

With end user authentication on, the POC's orbit can't enroll before the IdP sign-in in the kiosk, so this is the path it takes. Contrast, Run G: an enrollment made inside OOBE was bound to `defaultuser0` and survived both OOBE deleting that account and the `fleet-provision` deletion.

Options to evaluate in #57796:

- enroll MDM before the provisioning session;
- don't delete the profile or account until the end user's session has re-enrolled;
- have orbit re-enroll after teardown;
- have the server notice a device-side unenrollment.

Not yet isolated: whether the account delete or the profile delete triggers the removal.

## Logon-screen plugin vs temporary account

Both designs run the same fleetd work:

- orbit and MDM enrollment;
- software installs and scripts as SYSTEM;
- creating the local account from the IdP identity (`end_user_idp_account`);
- the Windows Hello PIN prompt.

They differ in where the end user sees Fleet's setup, and in which account is logged on while it runs. What follows is reasoning from the research and the live runs. Anything not yet tested is marked "untested".

### The flows, as the end user sees them

All three flows start with the same limited OOBE and end with the same Fleet screen in the user's own session.

**Shared start: limited OOBE.**

- **Shown:** region and keyboard (the admin can prefill them instead), the EULA, and network. Network is skipped when the device is wired or the .ppkg carries Wi-Fi.
- **Hidden:** the account and privacy pages.
- **Why keep network:** fleetd enrolls MDM during OOBE, which needs network. Later, at the logon screen, enrollment fails because nobody is logged on.

**A. Temporary account** (5.2, the POC):

1. A full-screen Fleet page: sign in with the IdP, setup progress, choose a password. A hidden temporary account is signed in behind it.
2. The logon screen. The user signs in with the new password. This can be made automatic.
3. Windows' first sign-in wait.
4. A Fleet screen in the user's session for user-specific items and PIN setup.

**B. Logon-screen plugin, macOS-shaped** (suggested first plugin version):

1. The logon screen shows one Fleet tile. The user signs in with the IdP, then chooses a password. The IdP sign-in is either a browser in the tile or a QR code scanned with their phone.
2. Windows' first sign-in wait.
3. A Fleet screen in the user's session: all setup progress, user-specific items and PIN setup. This is a soft gate. The user is signed in while software installs, as on macOS.

**C. Logon-screen plugin, hard gate:**

0. OOBE, limited to region/keyboard/license/network.
1. The logon screen with the Fleet tile: IdP sign-in, choose a password.
2. Still on the logon screen: a full-screen, read-only Fleet window shows device setup progress (software, profiles). There's no desktop until setup finishes.
3. Windows' first sign-in wait.
4. A Fleet screen in the user's session for user-specific items and PIN setup. It's often short or skipped.

**Shared end: the Fleet screen in the user's session.** It exists in all three flows, so it's designed once. In A and C it's short. In B it's the whole setup page, the same web page as A's kiosk, so A's work carries over.

**Design constraints:**

- **The Fleet tile only offers native fields:** text lines, links, buttons and password boxes. Flow C's progress UI is therefore a separate read-only Fleet window on the logon screen's desktop.
  - Keeping it read-only (no links, text input or web pages) avoids most of the risk, which comes from taking input before anyone has authenticated.
  - The POC showed a SYSTEM window on that desktop above both the lock screen and the sign-in UI. WebView2 won't run as SYSTEM. It does run there under a hidden low-privilege account with three narrow grants (iteration 5), and can show the IdP sign-in too (iteration 6), but it's slower than a native window and puts a browser on the sign-in screen.
  - An IdP sign-in browser there would be the expensive, risky version.
- **Windows' first sign-in can't be removed.** A policy turns off the "Hi" animation, which leaves a shorter wait.
- **Reboots.** If the device reboots mid-setup after the password was chosen, the user types it at the logon screen.

**Engineering note.** On a sealed OEM device, the plugin flows need a hidden auto-logon first. That logon installs fleetd and registers the plugin, then logs off to the logon screen. There's no earlier hook: no specialize pass runs, and `SetupComplete.cmd` doesn't run with OEM product keys. What the user sees during that logon is untested. The alternative is to register fleetd and the plugin offline from WinPE, as the rig did for the QEMU guest agent (untested for fleetd).

### Preparing a device for flow C

On a new device that hasn't been through Windows setup yet (a generalized OEM image), IT copies three files from Fleet onto the Windows volume, for example from a WinPE USB stick, and ships the device. No re-imaging. The files are:

1. **`unattend.xml` into `C:\Windows\Panther\`.** It sets language and keyboard and hides every other setup page, with no auto-logon, so Windows setup ends at the sign-in screen.
2. **The fleetd MSI, for example into `C:\fleet\`.** It carries the Fleet URL and enroll secret, and in a product also the credential provider and the progress window.
3. **A provisioning package (.ppkg) into `C:\ProgramData\Microsoft\Provisioning\`.** Windows runs it at first boot to install the MSI, so fleetd and MDM enroll during Windows setup, with Fleet holding every control.

When the end user turns the device on, Windows setup runs with nothing to click and stops at the sign-in screen with Fleet's window. Proven on the rig: [logon-plugin-poc/results.md](logon-plugin-poc/results.md#iteration-3-clean-recording-run-overlay-e2e3-host-4576).

### Comparison

| | Temporary account | Logon-screen plugin |
|---|---|---|
| **What the end user sees** | A Fleet page that looks like part of Windows setup, then the logon screen | The logon screen with a Fleet tile, then their own desktop |
| **Windows first sign-ins** | Two: the temporary account's (it can be hidden) and the end user's | One |
| **Password entry** | Choose it, then type it again at the logon screen. A one-shot auto-logon removes the second step | Choose it in the tile. The plugin signs the user in |
| **Fleet's UI** | The existing web setup page, in any design | Native tile fields: text, links, buttons, password boxes. Richer UI needs a browser on the logon screen, or moves to the user's first desktop |
| **Gate before the desktop** | Strong: no desktop until setup finishes | Strong for steps that run on the logon screen. Soft (a closable window) for steps that run on the user's desktop |
| **Before IdP sign-in** | A local admin is logged on behind an Edge kiosk. Every device built from the same answer file shares its password | No session. A hidden admin may exist, but nobody is logged on as it (except during the sealed-device bootstrap) |
| **Worst case before sign-in** | A kiosk escape gives whoever holds the device an admin desktop. Escape routes include Ctrl+Alt+Del, accessibility tools and Edge dialogs | An escape from the sign-in browser. A plugin crash is a LogonUI crash, which can lock users out |
| **MDM enrollment (#57796 loss)** | On sealed devices the enrollment is made in the temporary session, and deleting the account removed it (Run H2). Needs a fix | Nothing is deleted. On sealed devices the enrollment stays bound to the hidden admin |
| **Per-user setup** | Anything aimed at the logged-on user during setup targets the temporary account and is deleted with it | Can wait for, and run in, the user's own first session |
| **Teardown** | Logoff, then account and profile deletion, with retries. A failure leaves an admin account behind | None |
| **More users, reassigned devices** | Reset the device and provision it again | With a persistent plugin, the next person signs in with the IdP |
| **Password sync (#57799)** | Not possible | Possible, with the caveats below |
| **New code** | Go in fleetd, plus the existing web page. The POC exists | A native COM DLL (C++ or Rust; fleetd has no native code today), x64 and ARM64 builds, signing and MSI registration |
| **Testing** | Today's setup experience tooling | LogonUI and the secure desktop: hard to automate, and a bad release can lock users out of every device |
| **Platform risk** | Answer-file local accounts and auto-logon, still documented ([imageless risks](imageless.md#5-platform-risks-to-track)) | The credential provider API, stable since Windows Vista and used by GCPW, Duo, JumpCloud and Okta. Another vendor's provider can hide ours ([JumpCloud documents this](https://jumpcloud.com/support/troubleshoot-jumpcloud-windows-credential-provider-disabled)) |
| **Fit with macOS** | No macOS counterpart | Same shape as macOS: the account is created from the IdP identity during setup, and progress shows on the user's own desktop. A persistent plugin is the Windows counterpart of Platform SSO |

### Notes on the trade-offs

**Password sync (#57799) needs the plugin, but the plugin doesn't deliver it by itself.** #57799 asks that the local password match the IdP password, "with any IdP". Fleet's end user sign-in uses SAML, so Fleet never sees the IdP password. The possible routes are:

- **Sign in to Windows through the IdP at every logon.** The local password is random and the user never knows it. The PIN covers offline sign-in.
- **Capture what the user types into the IdP's sign-in page.** GCPW can do this because the page is Google's own. Across IdPs it's fragile, and it's impossible with passkeys or other passwordless sign-in.
- **IdP-specific password APIs.** For example, Entra's resource owner password grant, which doesn't work with MFA.

JumpCloud, when it uses an external IdP, has users "create a local password", the same as the POC ([JumpCloud](https://jumpcloud.com/support/get-started-self-service-account-provisioning)). Also, the POC already sets up a PIN at the first sign-in, and the PIN is what users type day to day. Settle what #57799 promises before it drives this decision.

**Two sizes of plugin.**

- **Setup-only.** The plugin is on the logon screen only between OOBE and the first account. It doesn't handle:
  - unlock;
  - offline sign-in;
  - password changes;
  - coexistence with Duo's or Entra's providers.

  That keeps the risk and the test surface small. It buys the experience and security gains in the table, but not password sync or additional users.
- **Persistent.** This is the GCPW or JumpCloud product. It handles:
  - every sign-in;
  - password changes;
  - offline sign-in and unlock;
  - additional users;
  - other vendors' providers hiding ours.

  That's an ongoing product surface, not a one-off project.

**Keep the native part thin.** The plugin is a COM DLL that LogonUI loads, so it can't be written in Go. The logic can stay in fleetd behind a local named pipe. The DLL then only draws the fields and hands Windows the credentials. Microsoft's [V2 credential provider sample](https://github.com/microsoft/Windows-classic-samples/tree/main/Samples/CredentialProvider) (C++) is the usual starting point.

**The sign-in browser is the riskiest piece of the plugin.** It's attack surface on the logon screen before anyone has authenticated, the same class of risk as a kiosk escape. The QR code route takes the browser off the device. That route has its own risk: someone holding a device could talk a user into approving it. So the approval page should show the device's serial number and model, and codes should expire quickly.

**The temporary account needs hardening either way, and that closes most of the security gap without a plugin.**

- **Keep the account instead of deleting it.** Turn `fleet-provision` into Fleet's managed local administrator, or replace it with that account (`orbit/pkg/managedaccount` on main: hidden from the logon screen, password owned by Fleet).
  - That avoids the Run H2 enrollment loss, if keeping the account is enough (not yet isolated).
  - Once fleetd starts, it replaces the password every device shares with a per-device one. The auto-logon value has to be updated to match.
- **On a generalized device, the kiosk account doesn't need admin rights at all,** because fleetd is installed as SYSTEM before logon (untested).
- **Lock the session down.** Use per-user policies for Task Manager, lock, switch user and accessibility shortcuts, plus the custom shell. A kiosk escape audit of the POC build is the cheapest first step.

**Open questions that affect both designs.**

- **User-scoped MDM payloads: no, not from an OOBE enrollment (POC iteration 2).** They stayed held when the enrollment was bound to `defaultuser0`, so both designs need an MDM step in the end user's session. The plugin gets that session right after sign-in. The temporary account gets it only after setup "finishes".
- **OOBE ending at the logon screen: yes (POC).** With a hidden local admin, hidden account pages and no auto-logon, OOBE ended at the logon screen on 25H2. See [logon-plugin-poc/results.md](logon-plugin-poc/results.md).
- **Recovery.** If the IdP sign-in can't complete, IT needs a way in on either design. Examples are the managed admin's escrowed password and #59615's troubleshooting mode.

### Recommendation

- **5.2: ship the temporary account.** Add the section 6 polish and the hardening above. It reuses the POC and Fleet's web setup page. Its two serious flaws, the MDM loss and the shared admin password, have fixes that don't need a new component.
- **Keep the front end separate from the flow in fleetd.** Then a logon-screen tile can later replace the kiosk page, and the orchestration, account creation and status logic carry over.
- **Decide on the plugin together with #57799 (5.3).** The plugin is the only route to signing in to Windows with the IdP, and to password sync.
  - If Fleet commits to that, build a persistent plugin and move the setup front end into it.
  - If #57799 settles for "choose a local password, use a PIN", a setup-only plugin's gains don't justify a native component in LogonUI on their own. Those gains are one first sign-in, no admin session before IdP sign-in, and no teardown.
- **A Flow C proof of concept passed** ([logon-plugin-poc/results.md](logon-plugin-poc/results.md)). It ran on a clean image with files copied in:
  - OOBE ended at the logon screen;
  - a read-only Fleet window showed the (faked) QR sign-in and setup progress over the logon screen;
  - a Rust plugin gated the password fields, created the account and signed the user in;
  - MDM enrolled in OOBE survived, and Fleet showed it On.

  It also surfaced the product work: the lock screen reappearing under the window, "Other user" bypassing the gate, and a state channel only SYSTEM can write.
- **Iteration 2 tested "enroll during OOBE, hold controls until the IdP sign-in"** ([results](logon-plugin-poc/results.md#iteration-2-hold-until-idp-sign-in-overlay-e2e2-host-4575)).
  - Real device profiles, a script and an install were released at the logon screen and finished 51 s after the sign-in.
  - User-scoped profiles did **not** reach the end user: the enrollment belongs to OOBE's `defaultuser0`, so Fleet keeps waiting for a user sign-in that never counts. The design needs an MDM step in the end user's session.
- **Iteration 3 reran it for a clean recording** ([results](logon-plugin-poc/results.md#iteration-3-clean-recording-run-overlay-e2e3-host-4576)). With the locale preset, OOBE showed no pages. Fleet's agent saw the logon screen within seconds, but the POC's PowerShell window took a minute to draw, so a product window must be native.
- **Iteration 4 made it close to production** ([results](logon-plugin-poc/results.md#iteration-4-native-window-retry-fleet-desktop-overlay-e2e4-host-4577)). A native window styled like Fleet's setup page draws the QR code 3 s after the sign-in screen, a Retry button works on the sign-in screen, and the run ends on Fleet Desktop's My device. A WebView2 spike found that Fleet's web page can't simply run there: WebView2 won't start as SYSTEM, and other accounts can't reach the sign-in desktop ([details](logon-plugin-poc/results.md#webview2-spike-fleets-web-setup-page-on-the-sign-in-screen)).
- **Iteration 5 put Fleet's existing web setup page on the sign-in screen** ([results](logon-plugin-poc/results.md#iteration-5-fleets-web-setup-page-on-the-sign-in-screen-overlays-e2e5-and-e2e6-hosts-4578-and-4579)). A hidden low-privilege account runs WebView2 there, and the page shows Fleet's real Windows setup experience (7-Zip and Chrome) with links and browser shortcuts blocked. The account's logon session gets narrow access to the window station, the sign-in desktop and the session's named objects; all of it is revoked and the account deleted afterwards. The QR code appears 14 s after the sign-in screen when WebView2 is warmed up during OOBE, 66 s without (native: 3 s).
- **Iteration 6 moved the IdP sign-in into that web page** ([results](logon-plugin-poc/results.md#iteration-6-idp-sign-in-in-the-web-view-overlays-e2e7-e2e8-and-e2e9-hosts-4580-to-4582)), with Fleet's existing Windows end user authentication and a local test IdP. Nothing on the server is faked: fleetd can't enroll until the end user signs in, Fleet links the IdP account, then fleetd enrolls and Fleet's setup experience runs. The trade-off is MDM: Windows refuses programmatic enrollment while nobody is signed in, so MDM enrolls a few minutes after the first sign-in and profiles arrive on the desktop, outside the gate. In exchange the enrollment belongs to the end user, and the user-scoped profile reached her. Gating profiles as well would need MDM enrolled in OOBE plus a new Fleet flow that links an IdP account to an already enrolled host. Two other product points: fleetd opens its own sign-in browser during OOBE (Edge over OOBE), and the web view must run below normal priority or it starves setup on machines without a GPU. The lock screen before the password step is gone (one Ctrl key press from SYSTEM).
- **Iteration 7 puts MDM back in OOBE with profiles held until that IdP sign-in** ([results](logon-plugin-poc/results.md#iteration-7-mdm-in-oobe-profiles-held-until-the-idp-sign-in-in-the-web-view-overlays-e2e10-and-e2e11-hosts-4584-and-4585)). fleetd and MDM enroll into a hold fleet during OOBE; the IdP sign-in on the sign-in screen links the account to the enrolled host through Fleet's real SSO, and the host is released: device profiles were verified at the sign-in screen 2 minutes later. A rig script stands in for three small server changes. The password step shows only Fleet's tile (a credential provider filter hides "Other user"). User-scoped profiles are again the open gap. Requirements collected for the production version: [requirements.md](logon-plugin-poc/requirements.md).
- **Iteration 8 tests who gets user-scoped profiles** ([results](logon-plugin-poc/results.md#iteration-8-who-gets-user-scoped-profiles-overlay-e2e12-over-e2e11-host-4585)). Windows serves them only to the one local account the MDM enrollment is bound to, and refuses a second or per-user enrollment. Moving the binding to the signed-in user (two registry values, as SYSTEM) works without unenrolling, for successive users. Deleting the bound account silently unenrolls the device. Proposal in [user-scoped-profiles.md](user-scoped-profiles.md).
- **Iteration 9 applies user-scoped settings for every local user without moving the enrollment** ([results](logon-plugin-poc/results.md#iteration-9-per-user-settings-through-the-mdm-wmi-bridge-overlay-e2e13-over-e2e11-host-4585)). As SYSTEM, Microsoft's MDM WMI bridge writes `./User` policies and installs user certificates by SID. Windows enforces them per session, and they survive reboots and MDM sessions. The recommendation in [user-scoped-profiles.md](user-scoped-profiles.md) is now fleetd plus the bridge, with per-user tracking in Fleet. That section also explains how Entra enrollments differ.
- **Iteration 10 closes the rig questions** ([results](logon-plugin-poc/results.md#iteration-10-binding-home-deletion-trigger-bridge-gaps-and-kiosk-audit-overlays-e2e14-to-e2e18-hosts-4585-and-4586)). Deleting the bound user's profile, not the account, unenrolls the device; binding the enrollment to SYSTEM or `_fleetadmin` works through reboots. The WMI bridge handles user SCEP certificates through Fleet's SCEP proxy (with the user signed in), ADMX-backed user policies and strings, and fast user switching; an MDM enrollment's value beats the bridge's. The kiosk audit found no way out of the web view, but production must turn off Shift+F10 in OOBE and needs BitLocker before the gate, since Windows Recovery's Command Prompt can edit an unencrypted OS volume. Design updates are in [production-design.md](production-design.md#ways-around-the-gate) and [user-scoped-profiles.md](user-scoped-profiles.md).

## Suggested next steps

1. **#57796.** Reproduce the MDM loss with the POC build, isolate account delete vs profile delete, and pick a fix. Keeping the account as Fleet's managed local administrator is one candidate.
2. **Logon-screen plugin.** Decide it together with #57799. The Flow C POC passed ([results](logon-plugin-poc/results.md)); the remaining experiments are listed under [Recommendation](#recommendation).
3. **Guide** ("Fleet provides your image"). Switch to "Fleet provides two files". Validate on one real OEM device:
   - an existing OEM `Panther\unattend.xml` to merge;
   - BitLocker "waiting for activation" volume from WinPE;
   - Wi-Fi-only;
   - 24H2 and 26H1.
4. **OEMs.** Ask Dell Configuration Services, HP and Lenovo whether they'll load a customer .ppkg plus unattend.xml that wasn't built in a partner console. Dell's service description says the .ppkg "must be created using the third-party provisioning console".
5. **Optional rig follow-ups.**
   - `DISM /Add-ProvisioningPackage` into Customizations, which is also the "Reset this PC" persistence path.
   - The ESP-hold-for-programmatic-enrollment test (a server branch treating `Programmatic && inOOBE` as `Pending`), to close the last ESP question for good.
