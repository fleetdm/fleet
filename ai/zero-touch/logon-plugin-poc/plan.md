# Logon-screen plugin POC (Flow C, hard gate): plan

**Status: done 2026-11-24, all phases passed. See [results.md](results.md).**

## Iteration 2: enroll during OOBE, hold every control until the IdP sign-in

Goal: test the design where MDM enrolls during OOBE with no IdP, Fleet holds all controls, and the IdP sign-in on the logon screen releases them before the desktop. Record a video.

- **Server-side hold, emulated with two fleets.** fleetd enrolls into "ZT hold 58692" (fleet 67, no controls). The fake sign-in drops the identity and moves the host to fleet 66, which has two device profiles and one user-scoped profile. It also runs a script and installs 7-Zip through the Fleet API. A product would do this server-side when the IdP sign-in completes.
- **All six steps check real signals:**
  - orbit's node key;
  - the Fleet MDM enrollment;
  - the two device policies in `PolicyManager\current\device`;
  - the script's marker file;
  - `7z.exe`.

  The agent nudges MDM syncs from the logon screen. After sign-in, it records where the user-scoped profile lands.
- **The agent runs as a service,** since Task Scheduler is unavailable during specialize.

Goal: prove on Windows 11 25H2 that a device can finish OOBE at the logon screen, have Fleet gate it there with a "Set up this computer" tile and a full-screen read-only Fleet progress window, then create the end user's account and sign them in, with a healthy MDM enrollment at the end. Flow C from the [README](../README.md#logon-screen-plugin-vs-temporary-account). This is a demo-quality POC on the zt-qemu rig, not product code.

## What the POC fakes or skips

- **IdP sign-in is faked.** The progress window shows a QR code wired to nothing. A host command drops a stub identity (name, email) on the device, standing in for "the user scanned and signed in". The real IdP path already works in PR #57617.
- **Setup steps are partly simulated.** A stand-in agent (Go, SYSTEM) gates on real signals (fleetd service running, Fleet MDM enrollment present) plus simulated installs with delays. In a product, orbit drives this from the setup experience status.
- **The plugin creates the account itself** (it runs as SYSTEM inside LogonUI), instead of handing the password to fleetd over a pipe.
- **The progress window is a PowerShell WinForms window.** A product version would be native code.
- Out of scope: sealed OEM devices, ARM64, signing, failure and recovery UI, reboots mid-setup, accessibility, IPC security, other credential providers.

## Components

| Component | Language | Role |
|---|---|---|
| `cp/` credential provider DLL | Rust (`windows` crate), cross-compiled from Linux (`x86_64-pc-windows-gnu`) | One tile, logon scenario only. Reads `C:\ProgramData\FleetZT\state.json` on a UI-thread timer. Until `ready`, shows status text and hides the password fields. When ready, shows "Welcome, <name>. Choose a password", creates the local account, serializes credentials so Windows signs the user in |
| `agent/` stand-in setup driver | Go, SYSTEM scheduled task at startup | Waits for the stub identity, runs the gated steps, writes `state.json`, launches the progress window on the logon screen's desktop (`winsta0\Winlogon`, console session), and unregisters the plugin after the user's session starts |
| `window/progress.ps1` | PowerShell WinForms | Full-screen, read-only: QR code and "Scan to sign in", then per-step progress from `state.json`. Closes itself when setup is ready, revealing the tile |
| Answer file and setup script | XML, cmd | Generalized first boot: specialize installs fleetd, the plugin, the agent task. oobeSystem hides account and privacy pages and creates a hidden admin with no auto-logon |

## Phases

1. **Toolchain.** rustup with the `x86_64-pc-windows-gnu` target and mingw-w64. Build an empty COM DLL to prove the pipeline.
2. **Spike: window visibility on the logon screen.** Boot a finished overlay sitting at the logon screen. From SYSTEM, launch the existing `topmost.ps1` onto `winsta0\Winlogon` in the console session. Screenshot. Decides whether the agent can own the window, or whether the plugin must create it from LogonUI's HWND (fallback).
3. **Minimal plugin.** Tile with text only, registered online on the spike overlay. Verify it appears, LogonUI stays stable, and `DefaultCredentialProvider` makes it the default tile.
4. **Gate, account and sign-in.** Timer-driven field updates from `state.json`; password and confirm fields; `NetUserAdd` plus group membership; `KERB_INTERACTIVE_UNLOCK_LOGON` serialization. Verify a sign-in lands on the new user's desktop.
5. **Agent and progress window.** Stub identity, gated steps, window launch and close, plugin removal after sign-in.
6. **End to end from the generalized base.** New overlay with the POC answer file and drops, its own SMBIOS UUID. Checks: OOBE ends at the logon screen; fleetd and MDM enroll during OOBE; the full Flow C sequence; the MDM enrollment survives and Fleet shows MDM On; screenshots for the doc.
7. **Write-up.** `results.md` here with what worked, what didn't, screenshots, and what productizing would need. Update the README and the designer doc's open questions.

## Decision points

- Phase 2 fails (window hidden behind LogonUI): try the plugin-owned window. If both fail, Flow C falls back to text in the tile, and the README says so.
- Phase 6 shows OOBE won't end at the logon screen without auto-logon: record it and fall back to a bootstrap auto-logon that logs off.

## Rig notes

- zt-qemu host (Azure, deallocated between sessions), gotchas in [experiments.md](../experiments.md).
- A broken plugin can wedge LogonUI. Recovery is offline: mount the overlay with ntfs-3g and delete the plugin's registry key with hivexregedit, or throw the overlay away.
- Use a fresh SMBIOS UUID suffix per end-to-end run.
