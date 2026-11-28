# Windows zero-touch with the logon-screen plugin: production design notes

Engineering detail behind [production-flow.md](production-flow.md): what happens on the device and in Fleet at each step, what replaces the POC's stand-ins, and the open decisions. User-scoped profiles and multiple users have their own doc, [user-scoped-profiles.md](user-scoped-profiles.md). Based on the POC in [logon-plugin-poc/](logon-plugin-poc/) and the decisions in [logon-plugin-poc/requirements.md](logon-plugin-poc/requirements.md). Anything marked **(new)** doesn't exist in Fleet today.

## Behind each step

| Step the end user sees | What happens behind it |
|---|---|
| 1. Turn on | fleetd installs, enrolls in Fleet and is held. It creates a hidden, low-privilege setup account for the web view and warms up the web view |
| 2. Windows setup | Windows MDM enrolls during setup, under setup's built-in account (`defaultuser0`), so the enrollment is bound to that account. Fleet creates its managed local admin account and escrows the password (#48720, #48721). No other profiles yet |
| 3. Sign-in screen | The web view runs as the hidden setup account, locked to Fleet's and the IdP's pages, without keyboard shortcuts, new windows or file access. A credential provider filter hides "Other user" and every other sign-in option |
| 4. After the IdP sign-in | Fleet links the IdP account to the device, records the end user, releases the hold and tells fleetd, which starts the setup experience at once (5 s in the POC). Device-scoped profiles apply and are verified at the sign-in screen |
| 5. Choose a password | Fleet's credential provider creates a local account named after the IdP account and signs the end user in. Password sync with the IdP is a later story (#57799) |
| 6. First sign-in | fleetd removes the logon-screen components and the hidden setup account. It moves the MDM enrollment's binding off `defaultuser0`, to SYSTEM or Fleet's managed local admin (decision below), without unenrolling **(new)** |
| 7. Desktop | fleetd applies the end user's user-scoped profiles and installs their user certificates **(new)**, see [user-scoped-profiles.md](user-scoped-profiles.md) |

## Why the managed local admin account is required

Windows binds a fleetd (non-Entra) MDM enrollment to one local account, and deleting that account's profile makes Windows delete the enrollment and roll back device policies, without Fleet noticing (iteration 8). Iteration 10 showed the trigger is the profile: deleting only the account leaves MDM working. Enrolled during OOBE, that account is `defaultuser0`, a disabled leftover whose profile admins and cleanup scripts delete. The end user's account isn't a good home either: people leave, and their profiles get removed.

Fleet's managed local admin is the one account Fleet creates, controls and escrows, and nobody should delete. So zero-touch needs it turned on:
- **MDM enrollment home.** After setup, fleetd moves the enrollment's binding to it (two registry values, as SYSTEM, no rollback and nothing resent). That's unsupported by Microsoft, but it's a one-time move that iterations 8 and 10 proved. `_fleetadmin` has no profile until someone signs in to it, so there's nothing to delete; after a break-glass sign-in there is.
- **Alternative home: SYSTEM.** Iteration 10 bound the enrollment to `S-1-5-18` and MDM kept working through reboots and both sync paths. SYSTEM's profile can't be deleted, so this closes the risk entirely. The cost: Windows reports LoginStatus `user`, and `./User` commands over MDM land on SYSTEM with 200, so Fleet must not send user-scoped commands over MDM to these hosts (the bridge design in [user-scoped-profiles.md](user-scoped-profiles.md) doesn't). If SYSTEM is chosen, the managed admin is still needed for break-glass, not for the enrollment.
- **Break-glass account.** While the sign-in screen gate is up, it's the account IT uses to get in (unlock design still open).
- **Still a risk.** If the enrollment lives on the managed admin and someone deletes its profile, the device silently unenrolls. Fleet should detect that (Windows' unenroll alert, which Fleet ignores today, or MDM going quiet while fleetd still checks in) and alert.

## What production replaces from the POC

| POC | Production |
|---|---|
| Empty hold fleet 67, host moved to fleet 66 by a lab script | A zero-touch setting on the real fleet **(new)** |
| Lab script writes Fleet's "end user authentication pending" record so an enrolled device may start the sign-in | Fleet allows the sign-in for held hosts **(new)** |
| Lab script records the end user after the sign-in | Fleet records it in the SAML callback **(new)** |
| Agent polls Fleet until setup is released | Fleet tells fleetd **(new)** |
| Unsigned Rust credential provider, Go agent and web view helper copied by hand | Signed components shipped and updated with fleetd **(new)** |
| Local test IdP (SimpleSAMLphp), hard-coded page allowlist | The customer's IdP from Fleet's settings, allowlist derived from them **(new)** |
| Hidden `ztadmin` admin from the answer file, no way in while the gate is up | Fleet's managed local admin, plus a break-glass unlock **(new)** |
| MDM stays bound to `defaultuser0`: user-scoped profiles never arrive, and deleting its profile unenrolls the device | fleetd moves the binding to SYSTEM or the managed local admin, and applies each user's user-scoped settings through the MDM WMI bridge; Fleet tracks user-scoped profiles per user **(new)** |
| The gate's state is a JSON file in `ProgramData`, and the rig's drive isn't encrypted | BitLocker on before the gate, and the gate's state from Fleet or a SYSTEM-only channel, not a file an offline edit can fake **(new)** |

## Ways around the gate

Iteration 10's kiosk audit ([results](logon-plugin-poc/results.md#iteration-10-binding-home-deletion-trigger-bridge-gaps-and-kiosk-audit-overlays-e2e14-to-e2e18-hosts-4585-and-4586)) found no way out of the web view: shortcuts, links and accessibility tools all stayed on the sign-in desktop. It found two ways around the gate that production must close:
- **Shift+F10 during OOBE** opens an administrator command prompt. Windows turns it off when `%WINDIR%\Setup\Scripts\DisableCMDRequest.TAG` exists, which the factory image or imageless files can include.
- **Windows Recovery** (Shift+Restart at the password step, or three failed boots at any point) offers a Command Prompt that can read and change the OS volume, including the gate's state and the plugin's registration, and Reset this PC, without credentials. With BitLocker on, Recovery asks for the recovery key first. So zero-touch needs BitLocker turned on before the gate (Fleet's disk encryption, escrowing the key), and the gate shouldn't trust anything an offline edit can change.

## Open decisions

- **Break-glass:** how the IT admin gets past the gate (an unlock code from Fleet, the filter lifting when setup fails, or both).
- **Setup failure:** what the end user sees when a required install fails, and whether they can retry or must call IT. Fleet's setup experience already has "cancel setup if software install fails"; the sign-in screen needs a matching end state.
- **Wrong person signs in:** whether the IdP account must match a pre-assigned user, or whoever signs in first owns the device.
- **No network in setup:** the network page shows when there's no cable; nothing else works offline. The sign-in page needs an offline message.
- **Enrollment home:** SYSTEM (can't be deleted, but LoginStatus reads `user`) or the managed admin (unless someone signs in to it). Recommended: SYSTEM.
- **Unenroll detection:** how Fleet detects and reports a silent unenroll (bound profile deleted), and whether fleetd can re-enroll on its own.
- **BitLocker timing:** encrypting before the gate adds time during setup; whether to require it, and what the end user sees while it runs.
- **Reset this PC:** allowed from Recovery without credentials. It starts setup over, which is fine only if fleetd and the plugin come back (imageless files in `Recovery\Customizations`, untested).
- **User-scoped profiles and multiple users:** see [user-scoped-profiles.md](user-scoped-profiles.md#open-questions).
