## Context

Draft PR #60106 (branch `victor/57796-windows-zero-touch`) implements the flow end to end: 148 files, about 8,100 added lines. It passed
full runs on a Windows 11 25H2 VM, including an admin cancel. It was written before product answered the open decisions, so Cancel goes
away, and D5, D6 and D7 are new.

The branch conflicts with `main`. Two of the conflicts need rework, not just a merge:

- `main` now selects the hosts that get Windows profiles through `host_mdm_uuid_owners`, so the hold's condition has to be written again for
  that query.
- `AddMigration` now takes a title, and the branch's migration is older than the newest one on `main`.

### Where each decision stands

| Topic | Decision | Status |
|---|---|---|
| MDM enrollment owner | SYSTEM | Decided |
| User-scoped profiles | Ship without them, #56911 | Decided |
| Sign-in after setup | Local password, IdP in #57799 | Decided |
| IT's way past the screen | Ctrl+Shift+X only brings back the Windows sign-in screen, for the managed local admin if there is one | Decided |
| Managed local admin | Optional | Decided |
| A required install fails | Block the device | Decided |
| Device profiles | Setup waits for them; a failed one doesn't block | Decided; after 3 hours setup fails if the fleet requires all software, and continues otherwise |
| BitLocker | Not before the IdP sign-in | Decided |
| Setting | None; the files on the device turn it on | Decided |
| No IdP connected | The sign-in page says that IT needs to connect one, and setup continues once they do | Decided; the wording is proposed |
| `unattend.xml` account | Random password during setup, deleted at the sign-in screen | Decided |
| Reset | Fleet's Reset action and Reset this PC with "Remove everything" bring zero-touch back | Decided; how is investigated first (group 10) |
| Output of `fleetctl` | A folder, not an MSI | Decided; contents and command name wait for a later investigation (question D) |
| Activities | Per host, no enabled or disabled activities | Decided |
| Cancel button, API and activity | Cut | Decided |
| Host status | Same as macOS: the MDM status is On, plus the draft PR's tag. No "Enrolling" | Decided |
| WebView2 runtime | Bundle it | Product asked whether it's possible; question I |
| Windows Hello PIN | None | Not answered, question G |

## Goals / Non-Goals

**Goals:**

- A device with the provisioning files goes from the box to a managed desktop with one IdP sign-in and one password choice.
- Nothing is delivered to the device before the IdP sign-in, and device-wide software and profiles are done before the desktop. A
  profile that fails or takes too long doesn't keep the end user from it.
- A host stays in MDM whichever local users are deleted.
- Each part merges to `main` without changing anything for existing customers.

**Non-Goals:** everything under "Not in the first release" in the proposal, and moving existing fleetd enrollments to SYSTEM. Those hosts
would lose user-scoped profiles until #56911.

## Decisions

### D1. Run setup on the sign-in screen

Fleet's credential provider and a web view run on the Windows sign-in screen, where nobody is signed in. **Alternative rejected:** a
full-screen browser in the session of a temporary administrator. An escape from that browser gives an administrator desktop, and deleting
the temporary account removed the device from MDM in testing.

### D2. The files on the device turn zero-touch on

There's no `windows_zero_touch_enabled` setting. fleetd decides at its first start and saves the answer. It asks for zero-touch only if both
are true:

1. It was installed from the zero-touch package, which sets `ORBIT_WINDOWS_ZERO_TOUCH`. A regular package doesn't.
2. Windows setup is still running.

It then sends `windows_zero_touch: true` when it enrolls, and the server holds the host if Windows MDM is on and the license is Premium.
Every other enrollment is a classic one, including the zero-touch package on a device that's already set up, and a regular fleetd installed
during Windows setup, for example with Autopilot.

The draft PR's setting is removed from the app config, fleets, GitOps and the UI, with its two activities and its IdP checks.
`windowsZeroTouchEnabledForHost` keeps only the license and Windows MDM checks, and moving a held host to another fleet no longer ends its
hold.

**Alternative rejected:** keeping the setting. Its main use is checking that an IdP is connected, and a message does that job better: a
device without an IdP waits and then continues. If IT forgot to turn the setting on, fleetd would take the gate down, and nobody could sign
in to the device without the managed local admin.

**Consequence to accept:** the device asserts the flag, so anything with an enroll secret can ask to be held, and being held skips the "end
user authentication required" refusal at enrollment. A held host gets no profiles, scripts or software without the IdP sign-in, so this
doesn't give it the fleet's settings. The same has to be true when the hold ends early because Windows MDM was turned off or Premium is
gone: if the fleet requires end user authentication, only the gate comes down.

**No IdP connected.** The server answers the start of a sign-in from a held host with its own error, and the page shows "Your IT team needs
to connect an identity provider (IdP) in Fleet before you can sign in. Once they do, select Sign in again." Today it shows a generic error.
The Sign in button already retries in the draft PR. fleetd gets the IdP's origin with its next config, so the web view can open the new IdP
without a restart. Removing the IdP isn't blocked: waiting devices show the message.

### D3. Hold on the server, not on the device

`windows_zero_touch_hosts` has one row per host with the status `awaiting_sign_in`, `setting_up`, `completed`, `failed` or `canceled`. The row is
written in the enrollment transaction. While the host is held, the profile reconciler leaves it out, its upcoming activities aren't
activated except a lock or unlock, and its setup experience doesn't start. The sign-in ends the hold and starts the queue in one transaction.

The word "release" isn't used: on macOS it means the end of setup experience (`apple_enable_release_device_manually`, `force_release`),
while the zero-touch hold ends at the start of setup. After the sign-in the status is `setting_up`, and `hold_ended_at` records when the
hold ended, by the sign-in or because Fleet canceled it.
**Alternative rejected:** an empty fleet that hosts are moved out of, which the proof of concept used. It needs a move for each host and
shows the wrong fleet meanwhile.

### D4. A single-use sign-in token

The sign-in URL that fleetd gets carries a random token for that hold. It's checked when the sign-in starts and again in the SAML callback,
and cleared on any status change. The host UUID alone can't end a host's hold.

### D5. Ctrl+Shift+X only brings back the Windows sign-in screen

Anyone holding the device can press it, so it has no effect in Fleet. The gate comes down on the device for good, the host stays held, and
fleetd doesn't report anything. After a restart, which Windows needs to reload its sign-in options, the managed local admin can sign in if
the device has one. The managed local admin isn't held, so a device that has been online with MDM on can have it already.

**Known limitation:** if it's pressed before the IdP sign-in, the host stays held, and nothing in Fleet ends that. IT gets in to
troubleshoot, and then resets the device, which brings back the sign-in page with the same hold (D11). After the IdP sign-in nothing is
held, so this doesn't affect a device blocked by a failed install.

**How:** the web view runs as a hidden account with no rights, so it can't take the gate down itself, and the password step is the
credential provider's own UI, without the web view. fleetd's broker, which runs as SYSTEM on the sign-in desktop, registers the hotkey
there, so one implementation covers every step. The broker stays until the end user signs in, also through the password step, where it
shows no view. When the key is pressed, it writes a file that only SYSTEM and Administrators can write, and fleetd takes the gate down.

**Probe result (2026-12-06, Windows 11 25H2 26200 on the QEMU rig):** a SYSTEM process started in the console session on
`winsta0\Winlogon` registered Ctrl+Shift+X with `RegisterHotKey`. A real key press (PS/2, not injected) fired it over the lock screen,
over LogonUI's focused password field, and over the WebView2 view with a focused text input. The X never reached the field or the page. A
low-level keyboard hook in the same process fired too. The fallback isn't needed.

### D6. fleetd retires the `unattend.xml` account

Windows setup skips its account page only if the answer file creates a local account, and the file has that account's password in plain
text. Nobody needs to sign in with it.

1. During Windows setup, fleetd changes the password to a random one that it doesn't save. From then on, nobody can sign in with the
   password from the file. fleetd tries on every step (every 2 seconds) until it works, whatever else fails in that step.
2. When the sign-in screen appears, fleetd deletes the account, its profile if it has one, and its entry under `SpecialAccounts\UserList`.

Details, proposed by engineering:

- fleetd acts only on an account with both a fixed name (`_fleetsetup`) and a fixed description (`Temporary account for Fleet zero-touch
  setup`), so it can't touch an administrator that IT created. The name becomes reserved for end user accounts. `fleetctl` takes both from
  fleetd's package (`zerotouch.SetupAccountName` and `zerotouch.SetupAccountDescription`) when it writes `unattend.xml`. The description
  stays at most 48 characters, the limit of Windows' own account tools.
- That the password was changed isn't saved. Windows can restart during setup and may apply the answer file again, so fleetd changes it
  again after a restart.
- Deleting waits for Windows setup to end, not for `SignInScreenUp`, which also requires that nobody is signed in.
- If setup ends early during Windows setup, the runner isn't finished until the account is gone.
- Try the account as a standard user. If Windows still skips its account page, use that.

### D7. Generate a folder

`fleetctl` writes a folder with the MSI, `unattend.xml`, an install script and a README. The .ppkg and the command's name wait for a later
investigation (question D). **Proposed:** start without a .ppkg. The `unattend.xml` already installs the MSI during Windows setup on our
test VM, and a .ppkg costs more than it gives:

- A .ppkg copied to the disk ran only on devices that had never been started. It was ignored on devices sealed again with `sysprep /oobe`.
- Microsoft's tool for building one runs only on Windows, and its command line couldn't include our installer. `fleetctl` also runs on macOS
  and Linux.

**Proposed:** `fleetctl` generates a new random password for the `unattend.xml` account for each folder, so a leaked one is good for that
folder only, and only until fleetd changes it.

### D8. Move the MDM enrollment to SYSTEM

Windows ties an MDM enrollment without Entra ID to one local account and deletes the enrollment when that account's profile is deleted.
fleetd changes two registry values to point it at SYSTEM, without unenrolling, and reports it. Windows then reports the login status `user`
for SYSTEM, which isn't a person, so the server stops treating it as one and holds user-scoped profiles with their own detail. Microsoft
doesn't document this. Registry edits, restarts and both sync paths were tested on Windows 11.

### D9. Deliver it in parts

The numbers are the task groups. Groups 2, 3, 5 and 6 were applied to current `main` one at a time and built, to check that they don't need
the others.

| Group | Size in the draft PR | Needs | Result on `main` |
|---|---|---|---|
| 2. Native sign-in components, CI, TUF release | 16 files, +2,426 | Nothing | Applies; type-checks for Windows (GNU target) |
| 3. Contract and SYSTEM binding | about 13 files, +260 | Nothing | Binding code applies and builds; its column and endpoint weren't split out |
| 4. Server hold and sign-in | about 38 files, +1,500 | Group 3 | Doesn't build yet: new migration signature and the reworked reconciler |
| 5. fleetd | 15 files, +2,860 | Group 3 | With the contract: one text conflict, builds for x64 and ARM64, unit tests pass |
| 6. Packaging and provisioning folder | 6 files, +163, plus the new folder | Group 2 in TUF to run, nothing to compile | Builds; template tests pass |
| 7. Frontend | about 10 files, +150, without Cancel and the setting | Group 4 | Not tried |
| 10. Reset | Not in the draft PR | Groups 4, 5 and 6 | Not started |

The sizes of groups 3 and 4 are estimates, because some files have to be divided. The setting isn't counted, because it goes away.

Groups 2, 3 and 6 can start now. Groups 4 and 5 can go in parallel after group 3, which is small. Groups 5 and 6 both need the
`windows-sign-in` target in `orbit/pkg/update/options.go`, so whichever merges first brings it. Group 1 has two fixes from the draft PR that
don't depend on the feature.

Nothing turns on until IT installs a package from group 6. Existing fleetd never sends the flag, so the server part
does nothing. A new
fleetd on an older server gets no zero-touch config and takes the gate down.

The contract in group 3 is the wire format that server and fleetd share: the enroll flag, the orbit config object, and the enrollment
account and result requests. Setup scripts aren't part of it: setup experience scripts are deprecated, and a script is packaged as software
instead.

### D10. Wait for device profiles

The draft PR waits only for software. macOS and Autopilot also wait for profiles, so zero-touch does too, with the same rule for
failures: a failed profile counts as done and never blocks, also when the fleet requires all software.

A profile is done once it's verified or failed, as on Autopilot's ESP. On macOS, verifying means the certificate is already on the device,
but on Windows only a proxied SCEP profile is ever verifying, and it means the device took the profile and enrolls with the CA afterward:
the certificate may not exist yet. The SCEP status probe usually settles it within a minute, and a certificate that never arrives fails
after the 1-hour grace period, which doesn't block. The server puts
the profiles in the setup status, in the field that macOS already uses, and queues missing ones the way the Autopilot release check does.
Setup that's still running 3 hours after it started, on a software install or a device profile, ends, like Autopilot's ESP timeout.
fleetd applies the limit on its own clock. If the fleet requires all software, setup fails: the end user sees "Setup couldn't finish" and
doesn't get in, and fleetd reports `failed` on the result endpoint. Otherwise the end user goes on to the password step and the steps still
running go on in the background. ESP shows a "Continue anyway" screen in that case; zero-touch simply continues until product decides
otherwise. When fleetd reports `failed`, Fleet cancels the setup steps still pending, records `canceled_setup_experience` as the ESP does at
its time limit (not when a required install failed, since Fleet recorded that already), and shows the host's zero-touch status as `failed`.
The server keeps listing the profiles for 24 hours after the sign-in, well past the limit, because a profile it stopped listing would look
done to fleetd.

### D11. A reset device goes through zero-touch again

Product moved this into the first release, so that IT can hand a device to the next person, and so that a device can start over after
Ctrl+Shift+X before the IdP sign-in. It covers Fleet's Reset action, which keeps provisioning packages
(`doWipePersistProvisionedData`), and Reset this PC with "Remove everything" on the device. Fleet's Wipe action, for lost or stolen
devices, removes provisioning data and isn't expected to bring zero-touch back.

How isn't known yet, so group 10 starts with an investigation on a VM. What we know: a .ppkg copied into `C:\Recovery\Customizations` never
ran, Windows documents `C:\Recovery\AutoApply\unattend.xml` for answer files after a reset, and OEM images that use extensibility points
make Windows ignore the AutoApply folder. The hold spec covers the server side: a host whose setup ended is held again with a new token,
one that was still waiting keeps its hold and token, and one that's setting up is held again only after it acknowledged Fleet's Reset.
**Known limitation:** the server only knows about a reset from the acknowledgment of Fleet's Reset command. After Reset this PC on the
device, or a Reset whose acknowledgment never reached Fleet, the host has reported osquery before, so it isn't held again. Open for product: whether "Keep my files" starts zero-touch again (proposed:
no, because the user accounts are kept), and whether one-time enroll secrets, which refuse a reset device today, are fixed here.

## Risks / Trade-offs

- **[Ctrl+Shift+X could bypass end user authentication]** Anyone holding the device can press it. → It doesn't change the hold, so the
  fleet's settings still need the IdP sign-in.
- **[A device after Ctrl+Shift+X stays held]** If it was pressed before the IdP sign-in, the host shows as waiting for sign-in and gets
  nothing. → Resetting the device brings it back to the sign-in page (D11).
- **[Devices ship before an IdP is connected]** → The message on the sign-in page, and the README and docs list the IdP as a requirement.
- **[Nobody can sign in to the device]** With the managed local admin off, and the `unattend.xml` account gone, no account is left after a
  break-out, or when Fleet doesn't hold the host (no Premium, Windows MDM off, older server). → The README and docs say to turn
  the managed
  local admin on. Otherwise the way out is to reinstall Windows and provision again.
- **[A credential provider bug locks people out]** It runs inside LogonUI. → Safe Mode skips the filter, unknown or unreadable state takes
  the gate down, and uninstalling fleetd unregisters it first.
- **[Windows Recovery can edit an unencrypted disk]** BitLocker isn't on before the sign-in. → Accepted by product for faster setup.
- **[A device that was wiped or reimaged is refused when one-time enroll secrets are on]** Its old MDM enrollment is still linked, and it
  presents the shared secret. New devices work. → Known limitation. The flag must not exempt a host, because the device asserts it.
- **[The password in the file works for a few seconds, or longer if fleetd doesn't install]** → Random password for each folder, and try a
  standard account.
- **[A later MDM enrollment isn't on SYSTEM]** fleetd stops moving enrollments once setup is finished. If MDM is turned off and on again
  later, the new enrollment is tied to a user account, and deleting that user's profile removes the device from MDM, as on any device
  enrolled by fleetd without Entra ID today. → Known limitation for the first release, in the docs.
- **[SYSTEM binding is undocumented]** → It's limited to zero-touch hosts, and a new enrollment starts without it.
- **[English only, and no local timeout if Fleet is unreachable]** → The key combination is the way out.

## Migration Plan

1. Merge the groups in the order in D9. Cut each from `main`, and keep PR #60106 as the reference until they're all in.
2. Release the `windows-sign-in` TUF target before any package that needs it.
3. Release the server, then fleetd, then document the `fleetctl` command.

Rollback: stop handing out the provisioning folder. Devices that are already waiting finish setup with the IdP sign-in, or IT gets in with
the key combination.

## Open Questions

- **D. Which new devices does the folder support, and what's the command called?** To be investigated later. `fleetctl provisioning-package`
  or `fleetctl package --provisioning`. Devices sealed again at the factory need a different route: the one tested signs a temporary
  administrator in once to install fleetd.
- **G. Windows Hello PIN.** Nothing handles it today. Recommendation: Fleet Desktop opens the Windows sign-in options once, at the first
  sign-in, or leave it out of the first release.
- **H. Tier.** The draft PR requires Premium. The story hasn't confirmed it.
- **I. WebView2 runtime.** Windows 11 has it. Recommendation: support only Windows 11 at first. Bundling Microsoft's standalone installer is
  small work, but its license terms and running it during Windows setup haven't been checked.
