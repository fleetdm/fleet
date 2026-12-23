# Lock and wipe hosts

![Lock and wipe hosts](../website/assets/images/articles/sysadmin-diaries-1600x900@2x.png)

_Available in Fleet Premium_

In Fleet, you can lock and wipe macOS, Windows, Linux, iOS, iPadOS, and Android hosts remotely when a host might have been lost or stolen, or to remotely prepare a device to be re-deployed to another end user. You can also wipe tvOS hosts. For macOS, Windows, iOS, iPadOS, and tvOS, wipe is performed via MDM commands. For Linux, wipe is [script-based](#linux-wipe-behavior). To prepare a Windows host for another end user, you can [reset](#reset-a-host) it.

Apple TVs (tvOS) can be wiped via MDM command. Lock, unlock, and clear passcode aren't available for Apple TVs, because tvOS doesn't support them.

Restricting wipe for iPhones and iPads to only company-owned iPhones and iPads is coming soon.

## Lock a host

1. Navigate to the **Hosts** page by clicking the "Hosts" tab in the main navigation header. Find the device you want to lock. You can search by name, hostname, UUID, serial number, or private IP address in the search box in the upper right corner.
2. Click the host to open the **Host details** page.
3. Click the **Actions** dropdown, then click  **Lock**.
4. A confirmation dialog will appear. Confirm that you want to lock the device. The host will now be marked with a "Lock pending" badge. Once the lock command is acknowledged by the host, the badge will update to "Locked".*

Lock works differently on each platform:

- **macOS**: If you unlock the host within 1 minute of locking it, it shows **Locked** until its next MDM check-in.
- **iOS and iPadOS**: Only available for company-owned ([supervised](https://support.apple.com/en-gb/guide/deployment/dep1d89f0bff/web)) hosts. Fleet collects the host's location as part of locking it, and doesn't show it as locked until it has the location. If you unlock the host within 1 minute of locking it, it shows **Locked** until its next MDM check-in.
- **Windows**: Fleet signs out all users, disables local accounts, blocks all sign-ins, and restarts the host. If an Active Directory group policy sets "Deny log on locally" or "Deny log on through Remote Desktop Services", that policy can replace Fleet's sign-in block when Windows next re-applies security policy (when the policy changes, or at least every 16 hours). Domain users can then sign in even though Fleet still shows the host as locked. On these hosts, also disable the end user's account in Active Directory when you lock the host in Fleet.
- **Linux**: The host may reboot about 10 seconds after it locks.
- **Android**: Available on company-owned and BYOD hosts. Fleet sets a PIN or password that it generates. On company-owned hosts, the whole device locks. On BYOD hosts, only the work profile locks, and the personal unlock doesn't change. There's no **Locked** badge. To get the PIN, see [Unlock a host](#unlock-a-host).

### Find a lost Android host

If a company-owned Android host is lost and you want to retrieve it, you can put it in lost mode. The device plays a loud sound and shows the contact details you choose, so whoever finds it knows how to return it.

Lost mode is available in Fleet Free and Fleet Premium. It's only supported on company-owned (fully managed) Android hosts. Fleet rejects lost mode commands for BYOD hosts.

Lost mode doesn't prevent access to the device. Anyone who knows the device's PIN or password can unlock it and exit lost mode.

To start lost mode, send the Android Management API's [`START_LOST_MODE`](https://developers.google.com/android/management/reference/rest/v1/enterprises.devices/issueCommand#CommandType.ENUM_VALUES.START_LOST_MODE) command as a [custom MDM command](https://fleetdm.com/guides/mdm-commands):

1. Save the payload below as a file named `android-start-lost-mode.json`. Replace the example values with your own. Each field is optional, but the payload must include at least one field other than `lostOrganization`.

```json
{
  "type": "START_LOST_MODE",
  "startLostModeParams": {
    "lostMessage": { "defaultMessage": "This device is lost. Please contact IT." },
    "lostPhoneNumber": { "defaultMessage": "+1 555 555 0100" },
    "lostEmailAddress": "it-helpdesk@yourcompany.com",
    "lostStreetAddress": { "defaultMessage": "Your Company, 123 Main St, Anytown" },
    "lostOrganization": { "defaultMessage": "Your Company" }
  }
}
```

2. Run the command against one host:

```shell
fleetctl mdm run-command --payload=android-start-lost-mode.json --hosts=$HOST_IDENTIFIER
```

You can also run it with the [REST API](https://fleetdm.com/docs/rest-api/rest-api#run-mdm-command). To check whether the device entered lost mode, see [Verify the MDM command result](https://fleetdm.com/guides/mdm-commands#step-4-verify-the-mdm-command-result).

When the device enters lost mode, it rings and shows a **This device was reported lost** screen with two options:

- **I found this device**: Silences the sound and shows your message, email address, and street address. From here, the finder can tap **Call owner** to call the `lostPhoneNumber`, or **Emergency** to place an emergency call.
- **This is my device**: Prompts for the device PIN or password. Entering it unlocks the device and exits lost mode.

If the end user recently exited lost mode, or you recently reset the device's password, Android may reject a new `START_LOST_MODE` command. The command result shows the `USER_EXIT_LOST_MODE_RECENTLY` or `RESET_PASSWORD_RECENTLY` status.

To take the device out of lost mode remotely, send the [`STOP_LOST_MODE`](https://developers.google.com/android/management/reference/rest/v1/enterprises.devices/issueCommand#CommandType.ENUM_VALUES.STOP_LOST_MODE) command the same way:

```json
{
  "type": "STOP_LOST_MODE"
}
```

### Find a lost iOS/iPadOS host

1. Navigate to the **Hosts** page by clicking the "Hosts" tab in the main navigation header. Find the locked device. You can search by name, hostname, UUID, serial number, or private IP address in the search box in the upper right corner.
2. Click the host to open the **Host details** page.
3. Under **Vitals**, click the **Location** link. If you don't see **Location**, click **View all**. Once the host is locked, **Location** shows "Reported by device" and the link opens the device's exact location in Google Maps. Until then, it shows an approximate location based on the host's public IP address.
4. While the device is locked, you can refetch device location data by clicking **Refetch**.

You can also manually send the [`DeviceLocation`](https://developer.apple.com/documentation/devicemanagement/device-location-command) command using a [custom command](https://fleetdm.com/guides/mdm-commands). This command will only work if the device is locked and in [Lost Mode](https://support.apple.com/en-gb/guide/security/secc46f3562c/web#sec49d5c5c50).

To view the location on Google Maps, use the latitude and longitude values from the command response in the following URL: `https://google.com/maps?q={latitude},{longitude}`

Example response:
```xml
  <key>Latitude</key>
  <real>37.33385013244351</real>
  <key>Longitude</key>
  <real>-122.01079213269968</real>
```

Example URL:
`https://google.com/maps?q=37.33385013244351,-122.01079213269968`

## Wipe a host

1. Navigate to the **Hosts** page by clicking the "Hosts" tab in the main navigation header. Find the device you want to wipe. You can search by name, hostname, UUID, serial number, or private IP address in the search box in the upper right corner.
2. Click the host to open the **Host details** page.
3. Click the **Actions** dropdown, then click **Wipe**.
4. Confirm that you want to wipe the device in the dialog.
   - **macOS, Windows, iOS, iPadOS, tvOS**: The host will be marked with a "Wipe pending" badge. Once the wipe command is acknowledged by the host, the badge will update to "Wiped".
   - **Linux**: No "Wipe pending" or "Wiped" badge is shown. See [Linux wipe behavior](#linux-wipe-behavior) below for details.

Wiping a host silently cancels all of its upcoming activities. No canceled activity entries are added to the host's activity history.

When wiping and re-installing the operating system (OS) on a Windows or Linux host, delete the host from Fleet before you re-enroll it. If you re-enroll without deleting, Fleet won't escrow a new disk encryption key. You don't need to delete Apple hosts. Learn more about [re-enrolling wiped Apple hosts](https://fleetdm.com/guides/lock-wipe-hosts#re-enrolling-wiped-apple-hosts).

Wait for the wipe to finish before deleting the host. Deleting a host removes Fleet's record of the commands it has already sent. If you delete while the wipe is still pending, Fleet can't confirm whether it finished. For Windows and Apple hosts, deleting the host before the wipe runs may hide the "Wipe pending" badge, but Fleet still wipes the host when it checks in over MDM.

If you're gifting a company-owned Apple host, or you want to prevent a host from automatically re-enrolling to Fleet for some other reason, first release the host from Apple Business (AB) and then delete the host in Fleet. Deleting in Fleet doesn't change the assignment in AB, so a host still assigned to Fleet comes back as a **Pending** host.

For Windows hosts, Fleet uses the [doWipeProtected](https://learn.microsoft.com/en-us/windows/client-management/mdm/remotewipe-csp#dowipeprotected) command by default. According to Microsoft, this leaves the host [unable to boot](https://learn.microsoft.com/en-us/windows/client-management/mdm/remotewipe-csp#:~:text=In%20some%20device%20configurations%2C%20this%20command%20may%20leave%20the%20device%20unable%20to%20boot.). Microsoft recommends doWipeProtected for lost or stolen devices because it keeps trying until the wipe finishes, even if someone turns the host off and on. On some hosts, the wipe stops at a firmware prompt to clear the TPM, and someone at the host has to accept it before the wipe continues. To skip the prompt, turn on the firmware setting that allows clearing the TPM without it before you wipe, for example "PPI Bypass for Clear Commands" on Dell. Check your hardware vendor's documentation for the setting on your hosts. To repurpose a Windows host for another end user, [reset it](#reset-a-host) instead.

If the wipe command fails (MDM protocol returns 500 in [MDM command results](https://fleetdm.com/docs/rest-api/rest-api#list-mdm-commands)), you can run a [fallback wipe script](https://github.com/fleetdm/fleet/blob/main/docs/solutions/windows/scripts/wipe-windows-device.ps1) via Fleet. This script validates and repairs WinRE (the most common cause of wipe failure), suspends BitLocker, and triggers the wipe locally via the WMI-to-CSP bridge, bypassing the MDM command queue.

For macOS hosts, Fleet uses Erase All Content and Settings (EACS) with the [default fallback behavior documented by Apple](https://developer.apple.com/documentation/devicemanagement/erasedevicecommand/command-data.dictionary#:~:text=devices%20always%20obliterate.-,Default,-%3A%20If%20EACS%20preflight).

### Re-enrolling wiped Apple hosts

When a company-owned Apple host re-enrolls through automatic enrollment (ADE) after a wipe, Fleet resets it so the next end user starts fresh. This happens whether you wiped the host in Fleet or the end user erased it on the device. Fleet automatically:
  - Cancels upcoming activities, including scripts and software installs queued while the wipe was pending
  - Clears software install and script statuses, so the host's **Software** tab, the end user's self-service page, and the host's scripts show no previous results
  - Clears label membership, then adds the host back to its built-in labels
  - Clears host vitals like disks, battery, operating system, and certificates until the host reports them again
  - Clears MDM command history
  - Deletes the escrowed disk encryption key and escrows a new one, if disk encryption is turned on for the host's fleet

Previous software install and script results aren't deleted. You can still open them from the host's past activities, or with the [Get script result](https://fleetdm.com/docs/rest-api/rest-api#get-script-result) and [Get software install result](https://fleetdm.com/docs/rest-api/rest-api#get-software-install-result) API endpoints.

Dynamic labels are re-evaluated when the host reports in. Manual labels aren't restored, so add the host back to them if needed.

Fleet also clears the host's past activities. To keep past activities and MDM command history, turn on **Preserve host activities on re-enrollment** in **Settings > Organization settings > Advanced options**. Fleet still clears the other data above.

Fleet doesn't reset an Apple host that re-enrolls manually, renews its MDM SCEP certificate, or migrates from another MDM solution. To start fresh in those cases, delete the host from Fleet before it re-enrolls.

### Linux wipe behavior

> **Best practice:** Before wiping production Linux hosts, run the wipe against a test host running the same distro and version as your production hosts, with the same disk layout, filesystem configuration (including any btrfs, LVM, or LUKS setup), and network drive usage. Different distros — and even different versions of the same distro — can behave differently. Confirm the outcome matches your expectations before wiping in production.

Linux wipe does not use an MDM command because there's no standard Linux MDM protocol. Instead, Fleet runs a [script](https://github.com/fleetdm/fleet/blob/HEAD/ee/server/service/embedded_scripts/linux_wipe.sh) that does the following:

1. All non-root users are logged out and their passwords are locked.
2. Network filesystems (NFS, CIFS/SMB, SSHFS, etc.) are detected via `/proc/mounts` and unmounted before any deletion begins, to avoid accidentally erasing data on remote storage. If `/proc/mounts` is not found, the script aborts entirely rather than risk unsafe deletion. However, **the script cannot guarantee it detects every network-backed path** — symlinks that resolve outside a detected mount point or unusual mount configurations may be missed. 

> **Note:** Before wiping, ensure all network drives are disconnected from the host and verify that no critical remote data is accessible from it.

3. btrfs snapshots are attempted to be deleted — using `snapper` if available, with a fallback to `btrfs subvolume delete`. This step runs before file deletion because read-only snapshots resist `rm -rf`. Snapshot deletion may not be complete if `snapper` is not installed and the fallback cannot access all subvolumes.
4. Deletion of non-essential user data is attempted: `/home/*`, `/tmp`, `/var/tmp`, `/var/log`, user caches, trash directories, and `/.snapshots`.
5. Deletion of system directories is attempted in this order: `/bin`, `/sbin`, `/usr`, `/lib`, `/opt`, `/etc`, `/var`, `/srv`, and finally `/nix/store` (if the directory exists). A read-only mount directly at `/nix/store` is remounted read-write before deletion. If remounting fails or the mount is not confirmed writable, Nix store deletion is skipped and an error is reported.
6. The host is halted via the kernel's sysrq interface.

The script will not cross filesystem boundaries — it uses `--one-file-system` (or `find -xdev` as a fallback) to avoid recursing into mounted filesystems. This is a safety measure, but it also means data on separately mounted filesystems at non-standard paths will not be erased.

#### Limitations

- This is a **best-effort, script-based** erase, not a hardware-level secure erase. There is no guarantee all data is removed. Data may be recoverable with forensic tools, particularly on SSDs without full-disk encryption.
- **Nix stores** are targeted at `/nix/store`. Only a read-only mount directly at that path is remounted; a read-only containing filesystem is not remounted. Deletion can still fail if the underlying filesystem is read-only or earlier deletions remove utilities needed to finish the wipe. This does not guarantee a complete wipe on NixOS.
- **Separate partitions or mount points** not covered by the paths listed above (e.g. a dedicated `/data` partition) will not be erased. If your hosts use non-standard disk layouts, the script may leave data intact on those volumes.
- **Network-mounted paths** are detected and skipped to protect remote storage, but detection relies on `/proc/mounts` being accurate and complete. **Disconnect all network drives before wiping** and confirm there is no network-backed storage accessible on the host at wipe time. If you are unsure, check what is mounted by running `mount` on the host before initiating the wipe.
- After the script completes, the host will halt and will not reboot into a usable state. Physical access and OS reinstallation will be required to bring the host back into service.


## Reset a host

Reset a Windows host to repurpose it for another end user. Reset removes the end user's files and keeps the provisioning packages on the host. The host must have MDM turned on. To wipe a lost or stolen host instead, see [Wipe a host](#wipe-a-host).

If you set up the host with a [provisioning package that installs Fleet's agent](https://fleetdm.com/guides/preinstall-fleets-agent-on-windows-with-a-provisioning-package), Windows reapplies the package after the reset, and the host comes back with Fleet's agent installed. Reset works without a provisioning package, but Fleet's agent isn't reinstalled.

1. Navigate to the **Hosts** page by clicking the "Hosts" tab in the main navigation header. Find the Windows host you want to reset.
2. Click the host to open the **Host details** page.
3. Click the **Actions** dropdown, then click **Reset**.
4. Confirm that you want to reset the host in the dialog. The host is marked with a "Reset pending" badge. Once the reset command is acknowledged by the host, the badge will update to "Reset". The badge clears when the host re-enrolls or turns on MDM again.

> **Note:** Unlike wipe, reset can be interrupted. If someone turns off the host while it resets, Windows can roll back the reset, and the host keeps its files. When the host checks in again, Fleet shows "Reset failed on this host." in the host's activity.

You can wipe a host while it's being reset:

- If the host shows "Reset pending", the wipe replaces the reset, and Fleet sends only the wipe.
- If the host shows "Reset", it already received the reset, so the wipe waits. Fleet sends the wipe only if the reset fails or Windows rolls it back. If the reset completes, the wipe is dropped, since the reset already erased the host.

After a reset, Fleet clears the host's previous end user, including an IdP username set by an admin. If end user authentication is turned on, the next end user signs in when the host comes back.

Deleting the host before the reset runs may hide the "Reset pending" badge, but Fleet still resets the host when it checks in over MDM.


## Unlock a host

1. Navigate to the **Hosts** page by clicking the "Hosts" tab in the main navigation header. Find the device you want to unlock. You can search by name, hostname, UUID, serial number, or private IP address in the search box in the upper right corner.
2. Click the host to open the **Host details** page.
3. Click the **Actions** menu, then click **Unlock**.
    - **macOS**: A dialog with the PIN will appear. Type the PIN into the device to unlock it.
    - **Windows, Linux, iOS and iPadOS**: The command to unlock the host will be queued and the host will unlock once it receives the command (no PIN needed).*
    - **Android**: There's no **Unlock** action. Select **View unlock PIN** instead. A dialog shows the PIN that Fleet set when it locked the host, and when the host was locked. Give the PIN to the end user to enter on the device.
4. When you click **Unlock**, Windows, Linux, iOS and iPadOS hosts will be marked with an "Unlock pending" badge. Once the host is unlocked and checks back in with Fleet, the "Unlock pending" badge will be removed. macOS and Android hosts do not have an "Unlock pending" badge as they cannot be remotely unlocked (the PIN has to be typed into the device).

Unlock works differently on each platform:

- **Linux**: Unlock restores each local account to its state before the lock. Accounts that never had a password, or that were already locked before the host was locked, stay locked. Accounts with an empty password get it back. The host reboots about 10 seconds after it unlocks, to restore the user interface. If the host loses connection to Fleet, the unlock may run again and reboot the host again.
- **Android**: **View unlock PIN** isn't available until the host acknowledges the lock, or after the host re-enrolls. The PIN is 6 digits unless the host's password policy requires more, like letters or a longer code. Viewing the PIN is logged as a `viewed_host_unlock_pin` activity. You can also get the PIN with `fleetctl mdm unlock` or the [REST API](https://fleetdm.com/docs/rest-api/rest-api#unlock-host).

### How to unlock offline iOS and iPadOS hosts

If an iPhone/iPad is turned off or restarted while locked, it will disconnect from Wi-Fi and can't be unlocked remotely. Connect your iPhone/iPad to your Mac with a USB and [share the network](https://support.apple.com/en-gb/guide/mac-help/mchlp1540/mac). After connecting your iPhone/iPad to the internet, in Fleet, head to the **Host details** page and select **Actions > Unlock**.

## Clear passcode on iOS, iPadOS, or Android host

You can remotely clear the passcode on an iOS, iPadOS, or Android device to help end users who have forgotten their passcode.

> Clear passcode is only available for company-owned or manually enrolled iOS/iPadOS hosts. It is not available for hosts with a personal MDM enrollment status, or hosts that are in Lost Mode or pending wipe.
> For Android hosts, the action is available for both BYOD and company-owned hosts. On a BYOD device, it removes the work profile passcode only (the user's personal device unlock is untouched). On a company-owned host, it removes the device passcode.

1. Navigate to the **Hosts** page by clicking the "Hosts" tab in the main navigation header. Find the iOS, iPadOS, or Android device you want to clear the passcode for.
2. Click the host to open the **Host details** page.
3. Click the **Actions** dropdown, then click **Clear passcode**.
4. A confirmation dialog will appear. Click **Clear passcode** to confirm.

The clear passcode activity will be logged in the host's activity feed.

On an Android host, Fleet doesn't let you clear the passcode while a lock is pending, or lock the host while a clear passcode is pending.

You can also clear the passcode using the [REST API](https://fleetdm.com/docs/rest-api/rest-api#clear-iosipados-host-passcode) or `fleetctl`:

```http
POST /api/v1/fleet/hosts/:id/clear_passcode
```

```shell
fleetctl mdm clear-passcode --host $HOST_IDENTIFIER
```

## Cancel a pending command


If you accidentally send a lock, wipe, clear passcode, or lost mode command to an Apple host, you can cancel the pending command via **Host details > Activity > Upcoming > MDM commands**, or via [Fleet's API](https://fleetdm.com/docs/rest-api/rest-api#cancel-hosts-pending-mdm-command).

The following MDM commands can be canceled:

| Command | Platform | Apple request type | Triggered by |
|---|---|---|---|
| Lock (macOS) | macOS | `DeviceLock` | **Actions > Lock** |
| Lock (iOS/iPadOS) | iOS/iPadOS | `EnableLostMode` | **Actions > Lock** |
| Wipe | macOS, iOS/iPadOS, tvOS | `EraseDevice` | **Actions > Wipe** |
| Clear passcode | iOS/iPadOS | `ClearPasscode` | **Actions > Clear passcode** |

Configuration profile installations and other MDM command types cannot be canceled.

Lock on Windows and Linux, and wipe on Linux run as scripts, not MDM commands. You can cancel them the same way: **Host details > Activity > Upcoming**, or via [Fleet's API](https://fleetdm.com/docs/rest-api/rest-api#cancel-hosts-upcoming-activity).

Wipe on Windows and lock, wipe, and clear passcode on Android aren't cancelable.

If a Windows host re-enrolls in MDM before it receives a pending lock or wipe, Fleet cancels the lock or wipe.

### Cancel from the UI

1. Navigate to the **Hosts** page and open the host's **Host details** page.
2. In the **Activity** card, select the **Upcoming** tab.
3. Eligible pending commands show a **Cancel** button. Click it.
4. A confirmation modal appears showing the command type. Confirm to cancel.
5. The command disappears from the Upcoming list. A `canceled_mdm_command` activity is logged in the host's activity feed and the global activity feed, recording the command type, host, and the user who canceled it.

### Cancel using the REST API

```http
DELETE /api/v1/fleet/hosts/:id/commands/:command_uuid
```
Returns 204 No Content on success. The command_uuid can be obtained from the [List MDM commands](https://fleetdm.com/docs/rest-api/rest-api#list-mdm-commands) endpoint.

**Authorization**: Global and fleet admins and maintainers can cancel commands. Observers, technicians, and the GitOps role receive 403 Forbidden.

### What happens when you cancel

- The command is deactivated in Fleet's MDM command queue and disappears from command listings. The canceled_mdm_command activity entry is the audit record.
- `NotNow`-deferred commands remain cancelable — only terminal results (acknowledged or errored) block cancellation.
- **Self-heal behavior**: Apple's MDM protocol cannot retract a command that a device has already fetched. If a device acknowledges a lock or wipe command after you canceled it, Fleet restores the host's state as if the command was never canceled — the host reports locked or wiped, and for `DeviceLock`, the unlock PIN is recovered so `POST /hosts/:id/unlock` returns it. If the device returns an `Error` result (command didn't run), no restore occurs.

## Lock and wipe using `fleetctl`

You can lock, unlock, wipe, and reset hosts using Fleet's command-line tool `fleetctl`:

```shell
fleetctl mdm lock --host $HOST_IDENTIFIER
```

```shell
fleetctl mdm unlock --host $HOST_IDENTIFIER
```

```shell
fleetctl mdm wipe --host $HOST_IDENTIFIER
```

```shell
fleetctl mdm reset --host $HOST_IDENTIFIER
```

`$HOST_IDENTIFIER` can be any of the host identifiers: hostname, UUID, or serial number.

Add the `--help` flag to any command to learn more about how to use it.

For macOS hosts, the `mdm unlock` command will return the six-digit PIN, which must be typed into the device in order to finish unlocking it. For Android hosts, it returns the PIN and the time the host was locked.

For Linux hosts, running `fleetctl mdm wipe` triggers the same script-based wipe as the UI action. Read the [Linux wipe behavior](#linux-wipe-behavior) section above before using this command on production hosts.

`fleetctl mdm reset` works on Windows hosts only.

*For Windows and Linux hosts, a script will run as part of the lock and unlock actions. Details for each script can be found in GitHub for [Windows](https://github.com/fleetdm/fleet/tree/main/ee/server/service/embedded_scripts/windows_lock.ps1) and [Linux](https://github.com/fleetdm/fleet/tree/main/ee/server/service/embedded_scripts/linux_lock.sh) hosts.

**For Linux hosts, the wipe action also runs a script. The wipe script can be found in GitHub for [Linux](https://github.com/fleetdm/fleet/tree/main/ee/server/service/embedded_scripts/linux_wipe.sh).

<meta name="articleTitle" value="Lock and wipe hosts">
<meta name="authorFullName" value="JD Strong">
<meta name="authorGitHubUsername" value="spokanemac">
<meta name="category" value="guides">
<meta name="publishedOn" value="2024-07-09">
<meta name="articleImageUrl" value="../website/assets/images/articles/sysadmin-diaries-1600x900@2x.png">
