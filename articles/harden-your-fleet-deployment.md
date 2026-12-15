# Harden your Fleet deployment

Fleet's defaults keep existing deployments working when you upgrade. Some security settings are opt-in because they change how hosts enroll or authenticate. If your organization needs a stricter setup, this guide shows which settings to turn on, what each one protects, and what to check first. These are server configuration options, and they apply to any Fleet server.

## Before you begin

Check these before you start:

- You can change the Fleet server's environment variables or YAML config file, and you can restart the server. If Fleet hosts your server, reach out to Fleet to change these settings.
- Your server runs Fleet 4.94.0 or later. Each section lists the version that added its setting.
- MDM is turned on for each platform where you want one-time enroll secrets.
- You have Fleet Premium, if you want to require signed requests from Linux hosts.

> **Warning:** These settings apply to the whole server, not to one fleet. Some of them stop a host from enrolling again with a global or fleet-level enroll secret. Read the "Before you turn it on" list in each section, and try the change on a test server if you have one.

## Set a server configuration option

Every setting in this guide has an environment variable and a YAML key. Use whichever your deployment already uses. This example turns on one-time enroll secrets for Windows.

1. Add the environment variable to the Fleet server's environment:

   ```sh
   FLEET_MDM_WINDOWS_ONE_TIME_ENROLL_SECRETS=true
   ```

   Or add the key to the server's config file:

   ```yaml
   mdm:
     windows_one_time_enroll_secrets: true
   ```

2. Restart every Fleet server instance. Fleet reads these settings when it starts.

## Turn on one-time enroll secrets

By default, when a host turns on MDM, Fleet installs fleetd with a global or fleet-level enroll secret. Every host in the fleet shares that secret, so anyone who gets it, for example from a fleetd package, can enroll a device to Fleet. With one-time enroll secrets, Fleet gives each device its own enroll secret. Orbit and osquery can each use it once. Fleet also refuses a global or fleet-level enroll secret for a host that has MDM turned on.

Each platform has its own setting, so you can turn them on one at a time.

### Windows

Available in Fleet 4.94.0 or later.

Before you turn it on:

- Update Windows hosts to fleetd 1.63.0 or later. With an older version, you have to reinstall fleetd to give a host a new one-time enroll secret.
- Rename any custom configuration profile named "Fleetd enroll secret". Fleet reserves that name.
- Remove `$FLEET_HOST_SECRET_` variables from custom configuration profiles and MDM commands. Fleet reserves them.
- Find devices registered in Windows Autopilot that you enroll with only a fleetd package and never turn on MDM. A package built with a global or fleet-level enroll secret can't enroll them after you turn the setting on. Turn on MDM for these devices instead.
- Don't reinstall fleetd with a package on a host that has MDM turned on. If the host has to enroll again, resend the "Fleetd enroll secret" profile instead.

Then set the option:

- Environment variable: `FLEET_MDM_WINDOWS_ONE_TIME_ENROLL_SECRETS=true`
- YAML key: `mdm.windows_one_time_enroll_secrets: true`

The setting only affects Windows hosts that have MDM turned on. If fleetd was already installed when a host turned on MDM, the host keeps its original enroll secret and stays enrolled. If it has to enroll again, resend the "Fleetd enroll secret" profile from **Host details > OS settings**.

> **Warning:** When MDM is turned off on a device that still runs fleetd, Fleet shows MDM as off and removes the enrollment when the host reports. Fleet isn't notified when a device is re-imaged, because fleetd is gone, so it still treats that device as enrolled. That device can't enroll fleetd with a package. To bring it back, enroll it in MDM again with Windows Autopilot, Microsoft Entra, or **Settings > Accounts > Access work or school**. If it can't enroll in MDM again, delete its host in Fleet. Fleet removes the old enrollment after the [`mdm.windows_enrollment_retention`](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-windows-enrollment-retention) period, which is 30 days by default. Then fleetd can enroll with a package.

> **Note:** A deleted Windows host that has MDM turned on enrolls again on its own. To keep a host from coming back, follow the [unenroll steps](https://fleetdm.com/guides/enroll-hosts#unenroll).

> **Note:** If you turn the setting off later, hosts that enrolled with a one-time enroll secret can't enroll again. Turn the setting back on, or reinstall fleetd with a package built with a global or fleet-level enroll secret.

Learn more in the [`mdm.windows_one_time_enroll_secrets`](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-windows-one-time-enroll-secrets) reference.

### macOS

Available in Fleet 4.93.0 or later.

Before you turn it on:

- Confirm that every Mac with MDM turned on runs the fleetd that Fleet installed when MDM was turned on. These Macs read the enroll secret from the "Fleetd configuration" profile.
- Find Macs that have MDM turned on, or are assigned to Fleet in Apple Business, and that run a fleetd package built with a global or fleet-level enroll secret. They can't enroll again with that secret after you turn the setting on. To enroll one again, resend the "Fleetd configuration" profile, or delete its host in Fleet and reinstall fleetd.

Then set the option:

- Environment variable: `FLEET_MDM_APPLE_ONE_TIME_ENROLL_SECRETS=true`
- YAML key: `mdm.apple_one_time_enroll_secrets: true`

Fleet binds each secret to the host's hardware UUID and serial number, so it can't enroll another device. Fleet also refuses a global or fleet-level enroll secret for a Mac that has MDM turned on. The same applies to a Mac assigned to Fleet in Apple Business. The setting covers every Mac that has MDM turned on, whether it enrolled through Apple Business or with a manual enrollment profile.

> **Note:** If you delete a Mac that has MDM turned on, Fleet also deletes its one-time enroll secret. See [Delete a host](https://fleetdm.com/guides/enroll-hosts#delete-a-host) for how to enroll it again.

Learn more in the [`mdm.apple_one_time_enroll_secrets`](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-apple-one-time-enroll-secrets) reference.

### Android

Available in Fleet 5.0.0 or later.

Set the option:

- Environment variable: `FLEET_MDM_ANDROID_ONE_TIME_ENROLL_SECRETS=true`
- YAML key: `mdm.android_one_time_enroll_secrets: true`

Fleet puts a one-time enroll secret in the managed configuration of Fleet's Android agent, instead of the fleet's enroll secret. A global or fleet-level enroll secret can't enroll as an Android host that Fleet already manages. If Fleet refuses a secret for an Android host, Fleet sends the device a new one.

## Turn off the static SCEP challenge for Apple MDM

Available in Fleet 4.94.0 or later. In Fleet 5.0.0 or later, the static challenge is off by default, so you can skip this section.

When an Apple host requests its MDM identity certificate, Fleet gives the host a one-time SCEP challenge tied to that host. Fleet also accepts a static challenge, which only the [manual enrollment profile](https://fleetdm.com/docs/rest-api/rest-api#get-manual-enrollment-profile) uses. Turn the static challenge off so that Fleet only accepts one-time challenges.

> **Warning:** When the static challenge is off, the manual enrollment profile isn't available, and manual enrollment profiles you downloaded earlier stop working. Hosts that are already enrolled aren't affected.

Set the option:

- Environment variable: `FLEET_MDM_APPLE_SCEP_STATIC_CHALLENGE_ENABLED=false`
- YAML key: `mdm.apple_scep_static_challenge_enabled: false`

Learn more in the [`mdm.apple_scep_static_challenge_enabled`](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-apple-scep-static-challenge-enabled) reference.

## Require end user authentication for every fleetd enrollment

Available in Fleet 4.91.0 or later. Skip this section if none of your fleets require [end user authentication](https://fleetdm.com/guides/end-user-authentication).

By default, some hosts can enroll in a fleet that requires end user authentication without completing it. The default exists so that older fleetd versions can still enroll. It also covers Macs that install fleetd before they turn on MDM. Turn it off to require end user authentication on every platform.

Before you turn it off, plan for the hosts that Fleet will block with `END_USER_AUTH_REQUIRED`:

- Hosts that use an installer built with `fleetctl package --bypass-end-user-auth`.
- Hosts that run a fleetd version from before end user authentication.
- Macs that install fleetd before they turn on MDM. On macOS, fleetd doesn't support IdP sign-in, so the Mac has to enroll in MDM first.

Then set the option:

- Environment variable: `FLEET_MDM_ALLOW_ORBIT_END_USER_AUTH_BYPASS=false`
- YAML key: `mdm.allow_orbit_end_user_auth_bypass: false`

On Linux and Windows, fleetd prompts the end user to sign in with your IdP. Hosts that enrolled before you required end user authentication can still enroll again.

Learn more in the [`mdm.allow_orbit_end_user_auth_bypass`](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-allow-orbit-end-user-auth-bypass) reference.

## Require signed requests from Linux hosts

Available in Fleet Premium, in Fleet 4.72.0 or later. Requires fleetd 1.46.0 or later.

Host identity certificates let fleetd sign its requests with a key stored in the host's TPM. The key can't be copied off the host. After every host has a certificate, you can make Fleet refuse unsigned requests.

> **Warning:** Host identity certificates only work on Linux hosts with TPM 2.0 and Linux kernel 4.12 or later. When you require signed requests, Fleet refuses unsigned fleetd requests from every host on the server. fleetd on hosts without a certificate, including macOS and Windows hosts, stops communicating with Fleet. Turn this on only if every host that runs fleetd is a Linux host with a certificate.

1. Generate fleetd with the `--fleet-managed-host-identity-certificate` flag. Follow [Generating fleetd with host identity certificates](https://fleetdm.com/guides/enroll-hosts#generating-fleetd-with-host-identity-certificates).
2. Install the new fleetd on every host.
3. Add the policy from [Migration](https://fleetdm.com/guides/enroll-hosts#migration) to confirm that every host has a certificate.
4. After every host passes the policy, set the option:
   - Environment variable: `FLEET_AUTH_REQUIRE_HTTP_MESSAGE_SIGNATURE=true`
   - YAML key: `auth.require_http_message_signature: true`

> **Note:** Signed requests use P384 elliptic curve cryptography, which needs about 50% more CPU on the Fleet server. Plan capacity before you roll this out.

Learn more in the [`auth.require_http_message_signature`](https://fleetdm.com/docs/configuration/fleet-server-configuration#auth-require-http-message-signature) reference.

### Reject certificate renewals from older fleetd

Available in Fleet 5.0.0 or later.

fleetd renews its host identity certificate before the certificate expires. The next fleetd release signs each renewal with the new key. After that, you can reject renewals from older fleetd versions. Update every host to the new fleetd first, then set the option:

- Environment variable: `FLEET_AUTH_REQUIRE_HOST_IDENTITY_RENEWAL_KEY_BINDING=true`
- YAML key: `auth.require_host_identity_renewal_key_binding: true`

## Keep these settings at their defaults

Some settings relax a security check to make testing or a migration easier. In a hardened deployment, leave each one at its default unless you have a specific need for it.

1. Search the server's environment and config file for the settings in this table.
2. Remove any setting you don't need.
3. Restart the server.

| Setting | Default | What happens when you turn it on |
| --- | --- | --- |
| [`server.websockets_allow_unsafe_origin`](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-websockets-allow-unsafe-origin) | `false` | Fleet doesn't check the `Origin` header on websocket connections. If a reverse proxy rewrites the header, configure the proxy to forward the correct one instead. |
| [`server.allow_private_network_integrations`](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-allow-private-network-integrations) | `false` | Fleet's integrations can send requests to private network addresses. Turn it on only if an integration, like your IdP or SCEP server, is on a private network. |
| [`server.allow_request_certificate_any_idp`](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-allow-request-certificate-any-idp) | `false` | Fleet turns off the identity checks on the Request certificate API. Use it only while you migrate, then turn it off. |
| [`mdm.allow_custom_activations`](https://fleetdm.com/docs/configuration/fleet-server-configuration#mdm-allow-custom-activations) | `false` | Users can add custom activations to Apple declaration (DDM) profiles. Fleet can't check a predicate before it reaches a host. |
| [`splunk.insecure_skip_verify`](https://fleetdm.com/docs/configuration/fleet-server-configuration#splunk-insecure-skip-verify) | `false` | Fleet doesn't verify the TLS certificate of your Splunk server. |

## Verify

1. In Fleet, open a Windows host that has MDM turned on and go to **Host details > OS settings**. With Windows one-time enroll secrets on, the "Fleetd enroll secret" profile is in the list.
2. Enroll a test device on each platform you changed, and confirm that it shows up in Fleet.
3. Check the activity feed for `host_enrollment_rejected` activities. Fleet records one when it refuses an enrollment, at most once per host and reason every 12 hours.

## Troubleshoot

**A host can't enroll again after its node key was deleted**

The host already used its one-time enroll secret, so it needs a new one. For a Windows host, select **Resend** on the "Fleetd enroll secret" profile in **Host details > OS settings**. The host enrolls again at its next MDM check-in. If the host runs a fleetd version older than 1.63.0, reinstall fleetd instead. For a Mac, resend the "Fleetd configuration" profile from the host's **Controls** tab, then restart fleetd. End users can't resend these profiles from the **My device** page.

**A re-imaged Windows device can't enroll with a fleetd package**

Fleet still treats the device as enrolled in MDM. Enroll it in MDM again, or delete its host and wait for the `mdm.windows_enrollment_retention` period. See the warning in [Windows](#windows).

**A host activity shows `host_enrollment_rejected`**

The activity includes the reason. Find the fix for each reason in [One-time enroll secret errors](https://fleetdm.com/guides/enroll-hosts#one-time-enroll-secret-errors).

**fleetd reports `END_USER_AUTH_REQUIRED`**

The host didn't complete end user authentication. On Linux and Windows, ask the end user to sign in when fleetd prompts them. On macOS, enroll the Mac in MDM first.

**Hosts stop checking in after you require signed requests**

Those hosts don't have a host identity certificate. On Linux hosts with TPM 2.0, install fleetd built with the `--fleet-managed-host-identity-certificate` flag. If other hosts are affected, like macOS or Windows hosts, set `auth.require_http_message_signature` back to `false`.

## Further reading

- [Fleet server configuration](https://fleetdm.com/docs/configuration/fleet-server-configuration)
- [One-time enroll secrets in the enroll hosts guide](https://fleetdm.com/guides/enroll-hosts#one-time-enroll-secrets)
- [One-time enroll secrets in the Windows MDM setup guide](https://fleetdm.com/guides/windows-mdm-setup#one-time-enroll-secrets)
- [Using host identity certificates](https://fleetdm.com/guides/enroll-hosts#using-host-identity-certificates)
- [End user authentication](https://fleetdm.com/guides/end-user-authentication)

<meta name="articleTitle" value="Harden your Fleet deployment">
<meta name="authorFullName" value="Dhruv Majumdar">
<meta name="authorGitHubUsername" value="karmine05">
<meta name="publishedOn" value="2026-12-03">
<meta name="category" value="guides">
<meta name="description" value="Turn on Fleet's opt-in security settings, like one-time enroll secrets, to control how hosts enroll and authenticate.">
