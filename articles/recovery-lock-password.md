# Recovery lock password

_Available in Fleet Premium_

Fleet can set a recovery lock password on Apple Silicon Macs enrolled to Fleet with MDM turned on. With recovery lock on, anyone who boots the Mac into recoveryOS has to enter this password first. This stops end users and bad actors from changing settings there, like turning off System Integrity Protection (SIP), lowering startup security, or reinstalling or erasing macOS. It's the macOS equivalent of a BIOS password on Windows and Linux.

> If an end user forgets their login password, use the host's [disk encryption key](https://fleetdm.com/guides/enforce-disk-encryption#use-disk-encryption-key-to-login) instead.

Fleet automatically generates, encrypts, and stores the password server-side. Admins can view or rotate it from the Fleet UI or API.

## Prerequisites

- macOS host with Apple Silicon (ARM)
- Host enrolled to Fleet with MDM turned on
- Fleet Premium license

## Enable recovery lock password

### UI

1. Go to **Controls > OS settings > Passwords**.
2. Select your desired fleet from the dropdown
3. Check **Turn on Recovery Lock password**.
4. Click **Save**

Fleet will begin setting passwords on eligible hosts automatically in the current fleet. Progress appears on each host's **Controls** tab.

### GitOps

Add `macos_recovery_lock_password_enabled: true` under `controls` in the fleet's YAML file, or in `fleets/unassigned.yml` for hosts that aren't assigned to a fleet:

```yaml
controls:
  macos_recovery_lock_password_enabled: true
```

Then run `fleetctl gitops`.

### API

For unassigned hosts:
```
PATCH /api/latest/fleet/config
```

```json
{
  "mdm": {
    "macos_recovery_lock_password_enabled": true
  }
}
```

For a specific fleet:

```
PATCH /api/latest/fleet/fleets/{fleet_id}
```

```json
{
  "mdm": {
    "macos_recovery_lock_password_enabled": true
  }
}
```

## View the password

1. Go to the **Host details** page for a macOS host.
2. Click **Actions > Show Recovery Lock password**.
3. The password is displayed in the modal.

This action is logged as a activities visible on the host's and the global activity feed.

### API

Use the [Get host's Recovery Lock password](https://fleetdm.com/docs/rest-api/rest-api#get-hosts-recovery-lock-password) endpoint.


## Rotate the password

Rotation generates a new password and pushes it to the device via an MDM command.

1. Go to the **Host details** page for a macOS host.

Then either: 

2. Click **Actions > Show Recovery Lock password**.
3. Click **Rotate password**.

or:

2. Select the **Controls** tab.
3. Find the Recovery Lock password row.
4. Click **Rotate**.


Requires maintainer role or higher.

### API

Use the [Rotate host's Recovery Lock password API](https://fleetdm.com/docs/rest-api/rest-api#rotate-hosts-recovery-lock-password) endpoint.


## Status tracking

Each host has one of these Recovery Lock password statuses:

| Status | Meaning |
| --- | --- |
| Verified | Fleet set a recovery lock password for the host. |
| Enforcing (pending) | Fleet is setting a recovery lock password for the host. |
| Failed | Fleet failed to set a recovery lock password for the host.|
| Removing enforcement (pending) | Fleet is unsetting the recovery lock password for the host. |

### Across hosts

1. Go to **Controls > OS settings > Passwords** and select a fleet.
2. The status table shows the number of hosts with each status. Statuses with no hosts are hidden.
3. Select a status to open the **Hosts** page, filtered to hosts with that status.

To find Macs at risk of a lockout, select **Failed**. You can also filter the **Hosts** page by Recovery Lock password status directly.

### On a single host

Recovery lock password status appears alongside other OS settings on the host's **Controls** tab. If the status is **Failed**, the row shows the error message.

### API

- Get the number of hosts with each status using the [Get Recovery Lock password status](https://fleetdm.com/docs/rest-api/rest-api#get-recovery-lock-password-status) endpoint.
- List hosts with a status using the [List hosts](https://fleetdm.com/docs/rest-api/rest-api#list-hosts) endpoint and the `os_settings_recovery_lock_password` parameter (`verified`, `pending`, `failed`, or `removing_enforcement`).
- Get a single host's status, and any error message, in `mdm.os_settings.recovery_lock_password` from the [Get host](https://fleetdm.com/docs/rest-api/rest-api#get-host) endpoint.

## Disable recovery lock password

Turn off the setting using the same path as enabling (UI, fleetctl, or API). Fleet will send a clear command to remove the password from enrolled hosts.

## How it works

- **Password format**: 6 groups of 4 alphanumeric characters separated by dashes (e.g., `A3B7-C9D2-E5F8-G4H6-J2K9-L7M3`). Characters that look similar (0/O, 1/I/l) are excluded for readability.
- **Encryption**: Passwords are encrypted with AES-256 using the server's private key before storage. They are never stored in plaintext.
- **Secret injection**: Passwords are injected into MDM commands at delivery time using placeholder expansion, so plaintext passwords never appear in the command queue.
- **Activities**: Fleet logs activities when a password is set, rotated, or viewed, and when the
  feature is enabled or disabled for a fleet. These appear on the host's activity timeline and in the global
  activity feed.

<meta name="articleTitle" value="Recovery lock password">
<meta name="authorFullName" value="Jacob Shandling">
<meta name="authorGitHubUsername" value="jacobshandling">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-03-13">
<meta name="description" value="Set, view, and rotate recovery lock passwords on Apple Silicon Macs with Fleet.">
