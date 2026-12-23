# Delete and re-enroll hosts

When a device is wiped, repaired, or handed to a new end user, its host record in Fleet can be deleted, reset, or carried over. Which one happens depends on the platform and how the device re-enrolls. This guide covers what Fleet removes, what it keeps, and when to delete the host first.

## Before you begin

- This guide describes Fleet 5.1. Earlier versions clear less when a host re-enrolls.
- To delete a host, you need permission to delete hosts in its fleet. See [role-based access](https://fleetdm.com/guides/role-based-access).
- If you're wiping the device, wait for the wipe to finish before you delete the host. See [Wipe a host](https://fleetdm.com/guides/lock-wipe-hosts#wipe-a-host).

## Decide whether to delete the host first

| Host | Delete before re-enrolling? |
|---|---|
| Apple, re-enrolling through automatic enrollment (ADE) | No. Fleet resets the host. |
| Apple, re-enrolling any other way | Only to start fresh. Fleet escrows a new disk encryption key either way, but keeps labels, statuses, and past activities. |
| Mac with a replaced logic board | Yes, but [unassign it in Apple Business first](https://fleetdm.com/guides/apple-mdm-setup#re-enrolling-after-a-logic-board-replacement). |
| Android | No. Fleet resets the host. |
| Windows | Yes, after a wipe or OS reinstall. For Autopilot, follow [these steps](https://fleetdm.com/guides/windows-mdm-setup#repurposing-or-re-enrolling-a-windows-device-via-autopilot). |
| Linux | Yes, after a wipe or OS reinstall. |

Deleting a Windows or Linux host first matters for two reasons:

- **Disk encryption key:** On Linux, Fleet won't escrow a new key while it has an old one. On Windows, Fleet might keep the old key if the disk is already encrypted when the host re-enrolls. The old key can't unlock the reinstalled disk.
- **End user authentication:** If you [require end users to authenticate](https://fleetdm.com/guides/windows-linux-setup-experience#require-idp-authentication), Fleet might not ask the next end user to sign in.

Fleet will clear this data automatically in a future release for [Windows](https://github.com/fleetdm/fleet/issues/49581) and [Linux](https://github.com/fleetdm/fleet/issues/59923).

## Delete a host

> **Warning:** You can't undo this. If you need the host's disk encryption key, select **Actions > Show disk encryption key** and copy it first.

1. Go to **Hosts** and select the host.
2. Select **Actions > Delete**.
3. Confirm that you want to delete the host.

If Fleet can't reach Apple Business (AB) to check an Apple host's assignment, the delete fails. Try again later.

### What Fleet removes

- Labels, policy results, software inventory, and vitals
- The disk encryption key
- Upcoming activities, which are canceled
- The host's past activities
- MDM command history, so Fleet can't report whether an in-progress command, like a wipe, finished
- Configuration profile statuses and setup experience results

### What Fleet keeps

- Entries in the global activity feed, including script and software install results. Fleet also adds an entry for the deletion.
- MDM enrollment. Deleting a host doesn't unenroll the device, which is why most hosts come back.
- The host's assignment in AB.
- The Mac's [Recovery Lock password](https://fleetdm.com/guides/recovery-lock-password). You can see it again if the Mac comes back without re-enrolling in MDM.

### Which hosts come back

To keep a host from coming back, follow the [unenroll steps](https://fleetdm.com/guides/enroll-hosts#unenroll) instead.

| Platform | Comes back | Which fleet? |
|---|---|---|
| macOS | Yes, unless Fleet's agent is uninstalled or its enroll secret is deleted. Hosts assigned to Fleet in AB come back right away as **Pending**. | Enroll secret's fleet. AB hosts go to AB's default fleet. |
| Windows | Yes, unless Fleet's agent is uninstalled or its enroll secret is deleted | Enroll secret's fleet. Hosts that got Fleet's agent when they turned on MDM, through [manual enrollment](https://fleetdm.com/guides/windows-mdm-setup#manual-enrollment), [automatic enrollment](https://fleetdm.com/guides/windows-mdm-setup#automatic-enrollment), or [Windows Autopilot](https://fleetdm.com/guides/windows-mdm-setup#windows-autopilot), go to "Unassigned." |
| Linux | Yes, unless Fleet's agent is uninstalled or its enroll secret is deleted | Enroll secret's fleet |
| iOS, iPadOS, tvOS | Yes, at the next MDM check-in, unless you unenroll it first. AB hosts come back right away as **Pending**. | Fleet it was in when it last enrolled, even if you've since transferred it. AB hosts go to AB's default fleet. |
| Android | Yes, at the next [status report](https://developers.google.com/android/management/reference/rest/v1/enterprises.devices), unless you unenroll it first | Fleet of the enrollment link or zero-touch configuration it last enrolled with, even if you've since transferred it. "Unassigned" if a zero-touch configuration's fleet was deleted. |
| ChromeOS | Yes, unless the extension is removed or its enroll secret is deleted | Enroll secret's fleet |

> **Note:** Google doesn't document when Android hosts send status reports. In testing, deleted Android hosts came back anywhere from less than an hour to several hours later, always within 24 hours.

### If you use one-time enroll secrets

If [Windows one-time enroll secrets](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-windows-one-time-enroll-secrets) are enabled, a deleted Windows host that has MDM turned on re-enrolls at its next MDM check-in, in the fleet it was in. If that fleet was deleted, it goes to the [default fleet](https://fleetdm.com/guides/windows-mdm-setup#set-a-default-fleet-for-new-hosts), or "Unassigned" if none is set.

A re-imaged Windows device, or one disconnected from MDM, can't enroll with a fleetd package built with a global or fleet-level enroll secret until you delete its host. Then install the package. Or turn on MDM again with Windows Autopilot, Microsoft Entra, or **Settings > Accounts > Access work or school**. A Windows host that you [reset](https://fleetdm.com/guides/lock-wipe-hosts#reset-a-host) or [wiped](https://fleetdm.com/guides/lock-wipe-hosts#wipe-a-host) in Fleet can enroll with such a package, for example its provisioning package, without being deleted.

If [macOS one-time enroll secrets](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-apple-one-time-enroll-secrets) are enabled, deleting a macOS host that has MDM turned on also deletes its one-time enroll secret. What happens next depends on how the host was enrolled:

- AB hosts show up as **Pending**. To re-enroll, wipe the host or run `sudo profiles renew -type enrollment`.
- Other Macs don't show up. To re-enroll, reinstall fleetd.

## Re-enroll a host without deleting it

Fleet matches the device to its existing host record. This table shows what happens to the data on that record:

| Data | Apple (ADE) | Apple (other) | Android | Windows | Linux |
|---|---|---|---|---|---|
| Fleet | Stays | Stays | Moves to the enrollment link's fleet | Stays | Stays |
| Dynamic labels | Cleared, then re-evaluated | Kept, then re-evaluated | Cleared | Kept, then re-evaluated | Kept, then re-evaluated |
| Manual labels | Cleared | Kept | Kept | Kept | Kept |
| Upcoming scripts and software installs | Canceled | Kept | Marked as failed | Cleared when MDM turns on again | Kept |
| Software install and script statuses | Cleared | Kept | Kept | Kept | Kept |
| Past activities | Cleared by default | Kept | Cleared by default | Kept | Kept |
| Disk encryption key | Replaced | Replaced | Not applicable | Might be kept | Kept |

Wiping a host in Fleet cancels its upcoming activities on every platform, before the host re-enrolls.

### Apple hosts that re-enroll through ADE

When a company-owned Apple host re-enrolls through ADE, Fleet resets it so the next end user starts fresh. This happens whether you wiped the host in Fleet or the end user erased it on the device. Fleet automatically:

- Cancels upcoming activities, including scripts and software installs queued while the wipe was pending
- Clears software install and script statuses, so the host's **Software** tab, the end user's self-service page, and the host's scripts show no previous results
- Clears label membership, then adds the host back to its built-in labels
- Clears host vitals like disks, battery, operating system, and certificates until the host reports them again
- Clears past activities and MDM command history, unless you [preserve them](#preserve-host-activities)
- Deletes the escrowed disk encryption key and escrows a new one, if disk encryption is turned on for the host's fleet

Manual labels aren't restored, so add the host back to them if needed.

Previous software install and script results aren't deleted. You can still open them from the global activity feed, or with the [Get script result](https://fleetdm.com/docs/rest-api/rest-api#get-script-result) and [Get software install result](https://fleetdm.com/docs/rest-api/rest-api#get-software-install-result) API endpoints.

### Apple hosts that re-enroll another way

Fleet doesn't do the full reset when an Apple host re-enrolls manually, or when a Mac migrates from another MDM solution. It only does the following:

- Deletes the escrowed disk encryption key and escrows a new one, if disk encryption is turned on for the host's fleet
- Cancels pending MDM commands
- Delivers configuration profiles again

To start fresh, delete the host before it re-enrolls.

Renewing the host's MDM SCEP certificate isn't a re-enrollment. Fleet doesn't clear anything.

### Android hosts

An Android host re-enrolls after a wipe, or after an end user removes and re-adds the work profile. Fleet automatically:

- Moves the host to the fleet of the enrollment link or zero-touch configuration it used
- Cancels pending MDM commands
- Marks pending software installs as failed
- Clears dynamic label membership
- Clears past activities, unless you [preserve them](#preserve-host-activities)

Manual, built-in, and host vitals labels stay in place, because they aren't tied to the previous enrollment. The host reports its disk and operating system vitals again when it re-enrolls.

### Windows hosts

When Fleet's agent (fleetd) re-enrolls, Fleet clears the host's policy results and its lock and wipe status, then collects vitals again. The host stays in its current fleet, even if fleetd was installed with another fleet's enroll secret.

When the host turns on MDM again, Fleet also clears its upcoming activities and setup experience results, and delivers configuration profiles again.

Labels, software install and script statuses, and past activities stay.

### Linux hosts

When fleetd re-enrolls, Fleet clears the host's policy results and its lock and wipe status, then collects vitals again. The host stays in its current fleet, even if fleetd was installed with another fleet's enroll secret.

Everything else stays, including the old disk encryption key and any upcoming activities. Scripts and software installs that were queued for the old operating system can run on the new one.

## Preserve host activities

By default, new Fleet instances clear a host's past activities when it's reset. If you need an audit trail across end users, keep them:

1. Go to **Settings > Organization settings > Advanced options**.
2. Turn on **Preserve host activities on re-enrollment**.
3. Select **Save**.

> **Note:** If you upgraded from a version without this setting, Fleet turned it on for you.

This setting applies to Apple hosts that re-enroll through ADE and to Android hosts. For Apple hosts, it also keeps MDM command history. Fleet still clears the other data listed above.

It doesn't change what happens when you delete a host. Fleet always removes a deleted host's past activities, but keeps them in the global activity feed.

## Further reading

- [Enroll hosts](https://fleetdm.com/guides/enroll-hosts)
- [Lock and wipe hosts](https://fleetdm.com/guides/lock-wipe-hosts)
- [IT asset disposition](https://fleetdm.com/guides/it-asset-disposition-with-fleet)

<meta name="articleTitle" value="Delete and re-enroll hosts">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="publishedOn" value="2026-12-23">
<meta name="category" value="guides">
<meta name="description" value="Learn what Fleet removes and keeps when you delete or re-enroll a host, and when to delete the host first.">
