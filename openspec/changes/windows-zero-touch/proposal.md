## Why

Today a Windows device gets Fleet's setup experience before the desktop only through Autopilot, which needs Microsoft Entra ID. Customers
without Entra ID still want to ship a device straight to the end user and have it arrive at a managed desktop with no IT hands on it. Story:
GitHub #57796, milestone 5.1.0. A working implementation is in draft PR #60106, and this change records what ships first.

## What Changes

- A new device with Fleet's provisioning files enrolls in Fleet and in Windows MDM while Windows setup is still running. Fleet holds the
  host: no profiles, scripts or software until the end user signs in.
- Windows setup ends at the sign-in screen, which shows Fleet's sign-in page instead of the normal sign-in options. The end user signs in
  with the company's identity provider (IdP), the fleet's settings, software and scripts are applied there, and the end user then chooses a
  local password and reaches the desktop.
- If a required software install fails, the device stays at the sign-in screen.
- Ctrl+Shift+X brings back the normal Windows sign-in screen, so that IT can sign in with the managed local admin, if there is one. It
  doesn't release what Fleet is holding.
- fleetd moves the Windows MDM enrollment to the SYSTEM account, so deleting a user can't remove the device from MDM.
- `unattend.xml` has to create a local account. fleetd changes its password to a random one it doesn't save, then deletes the account when
  the sign-in screen appears.
- `fleetctl` generates a folder with everything IT puts on the device: the installer, `unattend.xml`, an install script and a README.
- There is no setting. Zero-touch applies to a device that has the provisioning files. If no IdP is connected, the sign-in page says that IT
  needs to connect one, and setup continues once they do.
- Each zero-touch host gets a `zero_touch_host_added` activity.
- A device set up with zero-touch goes through it again after the Reset action in Fleet or Reset this PC with "Remove everything", so it
  can go to the next person, or start over after Ctrl+Shift+X before the IdP sign-in.

### Not in the first release

- User-scoped profiles on these hosts (#56911). They stay pending with an explanation.
- Moving a later MDM enrollment to SYSTEM. fleetd does it only until setup is finished.
- Signing in to Windows with the IdP password after setup (#57799).
- Turning on BitLocker before the IdP sign-in.
- The Cancel button, its API and its activity. The draft PR has them, and they're cut.
- A way to let a waiting host go from Fleet. After Ctrl+Shift+X before the IdP sign-in, IT resets the device.
- A new enrollment status.
- The .ppkg, and devices that were sealed again at the factory. Both are to be investigated later.
- New end user text, except the message for a missing IdP. The pages are the existing setup experience's.

No breaking changes.

## Capabilities

### New Capabilities

- `windows-mdm-system-binding`: fleetd moves Fleet's Windows MDM enrollment to SYSTEM, and the server holds user-scoped profiles for such
  enrollments.
- `windows-zero-touch-hold`: the server holds a host from its enrollment during Windows setup until the IdP sign-in, checks that sign-in,
  releases the host, and records activities.
- `windows-sign-in-screen`: the native components on the Windows sign-in screen, which are Fleet's credential provider and the locked-down
  web view, with their build, signing and release.
- `windows-zero-touch-agent`: fleetd drives setup on the device: the gate, the setup experience, the key combination, the `unattend.xml`
  account and the cleanup.
- `windows-provisioning-folder`: `fleetctl` generates the folder IT puts on new devices.
- `windows-zero-touch-reset`: a device set up with zero-touch goes through it again after a reset.

### Modified Capabilities

None. `openspec/specs/` has no capabilities for this area.

## Impact

- **Server** (`server/service`, `server/datastore/mysql`, `server/fleet`, `ee/server/service`, `server/sso`): a `windows_zero_touch_hosts`
  table, an `account_sid` column on `mdm_windows_enrollments`, new orbit endpoints, a new object in the orbit config, and conditions in
  the profile reconciler, the upcoming activities queue and the setup experience.
- **fleetd** (`orbit/pkg/zerotouch`, `orbit/cmd/orbit`, `orbit/pkg/update`, `client`): needs a fleetd release. It does nothing on a device
  that wasn't installed with the provisioning files.
- **Native code** (`orbit/windows-sign-in`): Fleet's first Rust code that runs on the sign-in screen, for x64 and ARM64, signed and released
  as its own TUF target, `windows-sign-in`.
- **fleetctl** (`cmd/fleetctl`, `orbit/pkg/packaging`): generates the provisioning folder.
- **Frontend**: the host's zero-touch state, the new activity, and a retry on the end user sign-in page.
- **Requirements for customers**: Windows MDM on, an IdP connected for end user authentication, and Fleet Premium (as implemented in the
  draft PR). The managed local admin is optional but recommended, because it's IT's way in to a device.
- **Docs**: user-facing docs go in a separate PR.
