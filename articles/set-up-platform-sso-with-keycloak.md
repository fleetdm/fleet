# Set up Platform SSO for macOS with Keycloak

*Passwordless sign-in for your Macs, with an identity provider you run yourself.*

## Key takeaways

- **Platform SSO without a cloud IdP.** Keycloak and the University of Oslo's open-source extension give Macs Platform SSO, with no Okta or Microsoft Entra ID.
- **Registered before the desktop.** Simplified Setup on macOS 26 registers the Mac and the user in Setup Assistant. With Fleet's end user authentication and a registration token, the user signs in once.
- **Keys bound to the hardware.** Users sign in with a Secure Enclave key, and Keycloak checks Apple's attestation, so only real, MDM-enrolled Macs can register.
- **Deployed as code.** The profile, its registration token, the extension app, and end user authentication all live in your GitOps repository.
- **One token, two places.** Keep the registration token identical in Keycloak and Fleet. Rotating it only affects Macs that haven't registered yet.

<a purpose="cta-button" href="/contact">Get a demo</a>

This guide shows how to set up Apple's Platform SSO with [Keycloak](https://www.keycloak.org/) as the identity provider (IdP), and deploy it with Fleet. Users register their Mac once, in Setup Assistant with Apple's Simplified Setup, and from then on sign in to Keycloak-protected apps with a hardware-bound key instead of a password. Everything on the server side is open source and can be run completely self-hosted. You don't need Okta or Microsoft Entra ID.

Keycloak doesn't speak Platform SSO out of the box. The University of Oslo's [Keycloak Platform SSO extension](https://github.com/unioslo/keycloak-psso-extension) adds it, and their [Weblogin SSO](https://github.com/unioslo/weblogin-mac-sso-extension) app is the macOS side.

Fleet already has guides for Platform SSO with [Okta](/guides/deploying-okta-platform-sso-with-fleet) and [Microsoft Entra ID](/guides/deploying-entra-platform-sso-with-fleet), and for [Apple account provisioning](/guides/deploying-apple-account-provisioning-with-fleet) with Fleet's own Platform SSO extension. This guide follows the same pattern for Keycloak. Like the Entra ID setup, it uses the Secure Enclave key method rather than password sync.

## How it works

Platform SSO has three phases. The Keycloak extension implements the server side of each:

1. **Device registration:** The SSO extension on the Mac creates a device signing key and a device encryption key and sends them, with an Apple attestation, to Keycloak's `/psso/enroll` endpoint. Keycloak checks the attestation against Apple's root CA, which proves a real, MDM-enrolled Mac with its serial number and UDID. It also needs either the user's access token or, in Setup Assistant, the registration token that the MDM profile carries.
2. **User registration:** With the `UserSecureEnclaveKey` method, the Mac creates an attested key for the user in the Secure Enclave and registers it at `/psso/userenroll`. The extension stores it as a Keycloak credential, so users and admins can see and revoke it.
3. **Sign-in:** macOS gets a nonce from `/psso/nonce`, signs a login request, and posts it to `/psso/token`. Keycloak checks the signatures and returns an ID token and a refresh token.

After that, the SSO extension intercepts browser requests to the Keycloak URLs in the profile and adds a `Platform-SSO-Authorization` header: the token, wrapped in an envelope signed with the device key. Keycloak's PSSO authenticator, placed right after **Cookie** in the browser flow, verifies the envelope and signs the user in without a login page. Keycloak still asks again when a token expires or an app forces it (SAML `ForceAuthn`, OIDC `prompt=login`), and the user confirms locally with Touch ID or their password.

> **Note:** With `UserSecureEnclaveKey`, the local macOS password stays local. Keycloak doesn't sync it. Users still unlock the Mac with their local password or Touch ID.

### Registering in Setup Assistant

macOS 26 offers two ways to register Platform SSO before the user reaches the desktop, as [Francis Augusto Medeiros-Logeay explains](https://francisaugusto.com/2026/platform-sso-simplified-setup/):

- **Simplified Setup** (`EnableRegistrationDuringSetup`): The MDM delivers the extension and profile during enrollment, and Setup Assistant registers the device and then the user. It needs no new MDM capability. This guide uses it.
- **Platform SSO during device enrollment:** The MDM answers the enrollment request with an HTTP 403 that points the Mac to the extension and the IdP, so registration happens before enrollment. It needs the MDM and the IdP to work together and isn't covered here.

In plain Simplified Setup, the user signs in to the IdP again at the device registration screen. This guide avoids that: Fleet's end user authentication already signed the user in, the registration token registers the device silently, and Weblogin reuses the token from that login to register the user.

## Prerequisites

- Keycloak 26.5 or later, with PostgreSQL or MariaDB. The extension doesn't support other databases yet.
- A public HTTPS hostname for Keycloak, such as `sso.acme.com`. Macs and Apple's CDN must both reach it.
- Fleet Premium 5.0 or later with MDM turned on and Apple Business connected.
- Weblogin SSO, built and signed with your own Team ID (see below).
- macOS 26 or later for Simplified Setup. Earlier versions register on the desktop after first login.

> **Important:** The Platform SSO extension must be code signed. Weblogin SSO is open source, so you build it with your own bundle ID (this guide uses `com.acme.WebloginSSO`), sign the app and its extension with your Apple Developer ID, and notarize it. The Team ID you sign with is the one that goes into the AASA file, the profile's `TeamIdentifier`, and the associated domains payload. If they don't match, macOS won't load the extension.

## Step 1: Install the extension in Keycloak

1. Download `keycloak-psso.jar` and its `.sha256` file from the [extension's releases](https://github.com/unioslo/keycloak-psso-extension/releases) and verify the checksum:

```bash
shasum -a 256 -c keycloak-psso.jar.sha256
```

2. Copy the jar into Keycloak's `/opt/keycloak/providers` directory.
3. Start Keycloak with the `declarative-ui` feature. It adds the extension's **Platform Single Sign-on** tab to the realm settings:

```bash
/opt/keycloak/bin/kc.sh start --features=declarative-ui
```

4. Set `KC_HOSTNAME` to the public URL (`https://sso.acme.com`) and, behind a TLS-terminating proxy, `KC_PROXY_HEADERS=xforwarded`. The issuer in Keycloak's tokens comes from this hostname, and it must match the `Issuer` in the Platform SSO profile exactly.

> **Important:** In the realm's **Sessions** settings, leave **Revoke Refresh Token** off. The extension uses the refresh token to identify the user at sign-in.

## Step 2: Publish the apple-app-site-association file

macOS only loads an SSO extension for a domain that names the app in its `apple-app-site-association` (AASA) file. Apple's CDN fetches this file from your Keycloak hostname.

1. Create the file with the Team ID and bundle ID of the SSO extension's app:

```json
{"authsrv":{"apps":["TEAMID.com.acme.WebloginSSO"]},"webcredentials":{"apps":["TEAMID.com.acme.WebloginSSO"]}}
```

2. Serve it at `https://sso.acme.com/.well-known/apple-app-site-association` with `Content-Type: application/json`, without redirects. Keycloak doesn't serve this path, so put it on the reverse proxy in front of Keycloak.

> **Tip:** The same reverse proxy is a good place to keep the admin console and `master` realm off the internet. Return 404 for `/admin/*` and `/realms/master/*` on public requests, and set `KC_HOSTNAME_ADMIN` to an internal URL.

## Step 3: Configure the realm

The examples use a realm named `fleet` and Keycloak's admin CLI, `kcadm.sh`. Each setting is also in the admin console.

1. Create the client scope `urn:apple:platformsso` (OpenID Connect).
2. Create a public OpenID Connect client. The extension expects the client ID `psso`; it isn't configurable yet.

```bash
kcadm.sh create clients -r fleet -s clientId=psso -s protocol=openid-connect \
  -s publicClient=true -s standardFlowEnabled=true \
  -s 'redirectUris=["weblogin-sso://idp-login-redirect"]'
```

3. Add `urn:apple:platformsso` as a default client scope of `psso`. The scope can stay empty, with no mappers. Optionally add `offline_access` as an optional scope.
4. If you use `offline_access`, raise the client's **Access token lifespan** under **Clients > psso > Advanced**. It sets how long a Platform SSO session lasts before the user re-authenticates. The extension's docs recommend about 8 hours (28800 seconds).
5. Enable the **Platform SSO** required action (`psso-required-action`) under **Authentication > Required actions**. It lets users see their Platform SSO credentials in the account console.
6. Copy the built-in **browser** flow (built-in flows can't be edited) and add two executions, both **Alternative**:
   - `psso-registration-authenticator`, right after **Cookie**. In Setup Assistant, Weblogin sends the refresh token from the device registration login, so the user doesn't type their password twice. Keycloak still asks for a second factor if the flow requires one.
   - `psso-authenticator`, after that and before **Kerberos**. It signs in registered devices without a password.
7. Bind the copied flow as the realm's browser flow. The extension's docs suggest a dedicated flow for the `psso` client instead, so the registration authenticator only runs there. Either works; the dedicated flow is tighter.
8. In **Realm settings > Platform Single Sign-on**, set the OIDC client ID to `psso`, turn on **Require registration token**, and enter a long random token:

```bash
openssl rand -hex 24
```

The registration token is what lets a Mac register silently during Simplified Setup. There's no user session yet, so macOS can't show a login sheet and Weblogin has no access token to send. Without a token configured, `/psso/enroll` falls back to the user's access token, which only works on the desktop.

> **Note:** If you script the Platform Single Sign-on tab with `kcadm.sh`, send the full component (name, `providerId`, `providerType`, `parentId`, and `config`). A partial update fails with `Invalid provider type 'null'`.

## Step 4: Build the Platform SSO profile

The profile has two payloads: the Extensible SSO payload that configures Weblogin, and a managed associated domains payload.

1. In the `com.apple.extensiblesso` payload, set:
   - `ExtensionIdentifier`: `com.acme.WebloginSSO.ssoe`, and `TeamIdentifier`: the Team ID you signed with.
   - `Type`: `Redirect`, with `URLs` for `https://sso.acme.com/realms/fleet/protocol/`, `https://sso.acme.com/realms/fleet/psso`, and `https://sso.acme.com/realms/fleet/psso/token`.
   - `RegistrationToken`: a Fleet secret variable, so the token never sits in your repository.
   - `ExtensionData`: `BaseURL` and `Issuer` set to `https://sso.acme.com/realms/fleet`, `ClientID` and `Audience` set to `psso`, and `SilentUserRegistrationDuringSetupAssistant` set to `true`.
   - `PlatformSSO`: `AuthenticationMethod` set to `UserSecureEnclaveKey`, and `UseSharedDeviceKeys`, `EnableRegistrationDuringSetup`, and `AllowDeviceIdentifiersInAttestation` set to `true`. `EnableRegistrationDuringSetup` turns on Simplified Setup. Keycloak needs the serial number and UDID in the attestation.
2. Add a `com.apple.associated-domains` payload that assigns `authsrv:sso.acme.com` to both the app (`TEAMID.com.acme.WebloginSSO`) and its extension (`TEAMID.com.acme.WebloginSSO.ssoe`).

The key lines of the SSO payload:

```xml
<key>RegistrationToken</key>
<string>$FLEET_SECRET_PSSO_REGISTRATION_TOKEN</string>
<key>PlatformSSO</key>
<dict>
  <key>AuthenticationMethod</key>
  <string>UserSecureEnclaveKey</string>
  <key>UseSharedDeviceKeys</key>
  <true/>
  <key>EnableRegistrationDuringSetup</key>
  <true/>
  <key>AllowDeviceIdentifiersInAttestation</key>
  <true/>
</dict>
```

> **Why the associated domains payload:** In Setup Assistant, macOS may not have verified the `authsrv` domain from Apple's CDN yet. The extension then loads with no associated domains, and macOS unloads it before registration. Managed associated domains fix that, the same pattern as the Simplified Platform SSO profile in [Deploying Platform SSO with Okta and Fleet](/guides/deploying-okta-platform-sso-with-fleet).

## Step 5: Deploy with Fleet

1. Store the registration token as a Fleet secret. In GitOps, set `FLEET_SECRET_PSSO_REGISTRATION_TOKEN` in your CI secrets. `fleetctl gitops` substitutes it when it uploads the profile.
2. Add the profile to the fleet's `controls.apple_settings.configuration_profiles` ([GitOps reference](/docs/configuration/yaml-files#apple-settings)).
3. Add Weblogin SSO to the setup experience software (`setup_experience: true` on the package in GitOps), so it's on the Mac before Simplified Setup reaches the Platform SSO registration screen.
4. In Keycloak, create a SAML client for Fleet in the same realm. Its client ID is the entity ID you give Fleet. Set the Name ID format to `email`, sign assertions with RSA-SHA256, and add `https://<your_fleet_url>/*` as a valid redirect URI, so `/api/v1/fleet/mdm/sso/callback` is covered.
5. In Fleet, add Keycloak under **Settings > Integrations > Authentication (SSO) > End users**, with the realm's SAML metadata URL (`https://sso.acme.com/realms/fleet/protocol/saml/descriptor`). Then turn on end user authentication (`controls.setup_experience.enable_end_user_authentication: true` in GitOps). Setup Assistant shows the Keycloak sign-in before enrollment, and Fleet knows which user owns the Mac. See [Setup experience](/guides/setup-experience#end-user-authentication) for details.

> **Important:** Keep the token identical in Keycloak and Fleet. Fleet stores the value it was last given, and an unset CI secret quietly becomes an empty string. Rotate it in both places together. Macs that already have the profile keep the old value until the profile is redelivered.

## Verify

1. On the Mac, check the registration state:

```bash
app-sso platform -s
```

Look for `"registrationCompleted" : true` and `"loginType"` set to the Secure Enclave key method.

2. In Keycloak, open the user under **Users > Credentials**. The Platform SSO key appears as a credential.
3. In Safari, open an app that signs in with Keycloak. It should sign in without a Keycloak login page.

## Production considerations

- **High availability:** Run Keycloak as a cluster behind a load balancer with a shared PostgreSQL or MariaDB database. The extension keeps device and key data in that database, so it follows the cluster.
- **Expose only what devices need:** Macs need the realm's `/protocol/` and `/psso` endpoints and the AASA file. Keep the admin console and `master` realm on an internal hostname.
- **Device lifecycle:** The extension has no device UI. Its REST API lists devices (`GET /realms/fleet/psso/device`), looks one up by serial number (`GET /realms/fleet/psso/device/<serial>`), and removes one (`DELETE /realms/fleet/psso/device/<serial>`). Calls need a bearer token for a user with the `mac-admin` role of a client named `psso-admin`. Call `DELETE` when Fleet wipes or retires a Mac. It removes only the device record, so check the user's Platform SSO credential under **Users > Credentials** too.
- **Token rotation:** Keycloak only checks the registration token when a Mac registers at `/psso/enroll`, so rotating it doesn't affect Macs that are already registered. A Mac that registers with the old token gets HTTP 400 until Fleet delivers the updated profile. Change the token in Keycloak and the Fleet secret together, then apply GitOps right away, so the window stays short.
- **Keep the registration token out of public profiles:** Anyone with the token can start a device registration. Attestation still limits it to real, MDM-enrolled Macs, but deliver the token only in MDM profiles, never in a profile that can be downloaded from a public URL.
- **Pin versions:** The extension builds against a specific Keycloak release. Upgrade both together and test registration before you roll out.

## Troubleshoot

**"associatedDomains=(null)" in the AppSSO log**

macOS hasn't verified the `authsrv` domain. Check that the AASA file is reachable without redirects and that the managed associated domains payload is installed. To force a re-check, reset `swcd` in the console user's session (`launchctl asuser <uid> swcutil reset`) and restart `AppSSOAgent`.

**PlatformSSO error -1008 during Simplified Setup**

Registration needed user interaction, which Setup Assistant doesn't allow. The realm doesn't require a registration token, or the profile doesn't carry one.

**HTTP 400 from `/psso/enroll`**

Keycloak rejected the registration token. Compare the value in Keycloak's Platform Single Sign-on tab with the Fleet secret, then redeliver the profile.

**Registration fails although the profile has a token**

Every token the profile sends must match the one in Keycloak's Platform Single Sign-on tab, even when **Require registration token** is off. A token that matches nothing, or a realm with no token configured, gets HTTP 400. Set the same token in Keycloak, or remove `RegistrationToken` from the profile.

**Fleet can't fetch Keycloak's SAML metadata**

Fleet 4.93 and later block requests to private IP addresses. If Fleet reaches Keycloak on an internal address, set `FLEET_SERVER_ALLOW_PRIVATE_NETWORK_INTEGRATIONS=true`, or use the public metadata URL.

**Keycloak shows a login page despite registration**

The realm still uses the built-in browser flow, or the PSSO authenticators sit below a step that runs first. Bind the copied flow and keep both PSSO executions right after **Cookie**.

To read the relevant log lines on a Mac, filter for the AppSSO subsystem:

```bash
log show --last 30m --style compact --predicate 'subsystem BEGINSWITH "com.apple.AppSSO"'
```

## Further reading

- [Deploying Platform SSO with Okta and Fleet](/guides/deploying-okta-platform-sso-with-fleet)
- [Deploying Entra ID Platform SSO with Fleet](/guides/deploying-entra-platform-sso-with-fleet)
- [Deploying Apple account provisioning with Fleet](/guides/deploying-apple-account-provisioning-with-fleet)
- [Setup experience: end user authentication](/guides/setup-experience#end-user-authentication)
- [GitOps reference](/docs/configuration/yaml-files)
- [Single sign-on (SSO) in Fleet](/docs/deploy/single-sign-on-sso)
- [Keycloak server features](https://www.keycloak.org/server/features)
- [Keycloak Platform SSO extension](https://github.com/unioslo/keycloak-psso-extension)
- [Weblogin SSO extension for macOS](https://github.com/unioslo/weblogin-mac-sso-extension)
- [Platform Single Sign-on Simplified Setup](https://francisaugusto.com/2026/platform-sso-simplified-setup/) by Francis Augusto Medeiros-Logeay

## See it live

- **Get a demo:** [Talk to us](/contact) about Platform SSO and end user authentication with your own identity provider.
- **Join a GitOps training session:** In our [hands-on workshop](/workshops), you manage profiles, software, and setup experience in Git, review changes in pull requests, and deploy through CI.


<meta name="articleTitle" value="Set up Platform SSO for macOS with Keycloak">
<meta name="authorFullName" value="Henry Stamerjohann">
<meta name="authorGitHubUsername" value="headmin">
<meta name="publishedOn" value="2026-12-10">
<meta name="category" value="guides">
<meta name="description" value="Set up Platform SSO for macOS with a self-hosted Keycloak, register Macs in Setup Assistant, and deploy it all with Fleet.">
