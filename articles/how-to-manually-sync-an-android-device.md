# How to manually sync an Android device

For testing, if you have physical access to the Android host, you can sync manually to speed things up. The steps depend on how the host is enrolled.

## Personally owned hosts (work profile)

1. Go to your Work Profile in **Settings**:
   1. Google devices: select your name at the top of **Settings**, then select your Work Profile.
   2. Samsung devices: select **Google**, then select your Work Profile.
2. Scroll to the bottom and select **Device Policy**.
3. Select the three dots in the upper right corner, then select **Sync policies**.
   - The message at the top of the screen should change to "Synced now".

## Company-owned hosts (fully managed)

Fully managed hosts, including hosts enrolled with [zero-touch](https://fleetdm.com/guides/android-zero-touch-enrollment), don't have a work profile. Android Device Policy manages the whole device instead.

1. Go to **Settings > Google > All services**, then select **Device Policy**.
2. Select the three dots in the upper right corner, then select **Sync policies**.

Menu names can vary by manufacturer and Android version. If you can't find these options, restart the host, which also triggers a sync.

## Turn on developer options

On some devices, you may need to enable developer options first.

1. Go to **Settings > About phone**, and select **Build number** seven times.
   - A message will display during this period: "You are now _x_ steps away from being a developer."
2. Enter your PIN when prompted.
   - After successfully authenticating, a message will appear: "You are now a developer!"

To disable Developer options:

1. Go to **Settings**:
   - Google devices: select **System > Developer options**.
   - Samsung devices: select **Developer options** at the bottom of Settings, under About phone.
2. At the top, select the toggle to turn off Developer options.

## How Android hosts get changes from Fleet

Fleet only communicates with Android hosts directly for certificate delivery. For all other features, Fleet and each host communicate through Google's Android Management API (AMAPI). Fleet delivers these changes by updating the host's policy, which is stored on Google's servers:

- [Software deployment](https://fleetdm.com/guides/install-app-store-apps)
- [Configuration profiles](https://fleetdm.com/guides/custom-os-settings)
- [App configuration](https://fleetdm.com/guides/install-app-store-apps#managed-configuration)

Each change follows the same steps:

1. Fleet updates the host's policy on Google's servers (via AMAPI). For example, when you install an app, Fleet adds it to the policy's application list.
2. The next time the host syncs with Google (around an hour), Google delivers the updated policy and the host applies it. In this example, the host installs the app.
3. The host sends a status report to Google, and Google forwards it to Fleet. Fleet then updates the host's details, such as the app's status.

```mermaid
sequenceDiagram
    participant Fleet
    participant Google as Google (AMAPI)
    participant Host as Android host

    Note over Fleet: Status: Install pending
    Fleet->>Google: 1. Update ApplicationPolicy
    Host->>Google: Syncs with Google
    Google->>Host: 2. Deliver updated policy
    Note over Host: Installs app
    Host->>Google: 3. Send status report
    Google->>Fleet: Forward via Pub/Sub
    Note over Fleet: Status: Installed
```

Fleet doesn't control when steps 2 and 3 happen. Sometimes changes don't appear immediately due to Google rate limiting, so a status like "Install pending" can stay in Fleet longer than you'd expect.

Host details, like the OS version and installed software, also come from these status reports. That's why there's no **Refetch** button for Android hosts.

Some changes don't use the host's policy, so manually syncing won't speed them up:

- Commands (lock, wipe, etc.): Google immediately sends the command to the device.
- Certificates: deployed by the Fleet app. Takes up to 15 minutes unless the device has low battery or is in power saving mode. In that case, open the Fleet app to speed up delivery.

<meta name="articleTitle" value="How to manually sync an Android device">
<meta name="authorFullName" value="Steven Palmesano">
<meta name="authorGitHubUsername" value="spalmesano0">
<meta name="category" value="guides">
<meta name="publishedOn" value="2026-04-09">
<meta name="description" value="Learn how to manually sync an Android device.">
