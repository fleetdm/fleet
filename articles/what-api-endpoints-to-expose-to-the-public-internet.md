# Which API endpoints to expose to the public internet?

This guide details which API endpoints to make publicly accessible.

These are inbound endpoints, on your Fleet server. For the routes your Fleet server needs to reach (outbound), see the [reference architectures](https://fleetdm.com/docs/deploy/reference-architectures#using-a-proxy).

## Managing hosts that can travel outside VPN or intranet

If you would like to manage hosts that can travel outside your VPN or intranet, we recommend only exposing the osquery endpoints to the public internet:

- `/api/osquery/*`
- `/api/v1/osquery/*`

## Fleet Desktop

If you're using Fleet Desktop, `/api/*/fleet/device/*/desktop` must be exposed in the API, and for the end user **Fleet Desktop > My device** page `/device/*` and `/assets/*` must be exposed.

For full Fleet Desktop and scripts functionality, `/api/fleet/orbit/*` and`/api/fleet/device/ping` must also be exposed.

## Using fleetctl CLI from outside of your network

If you would like to use the fleetctl CLI from outside of your network, the following endpoints will also need to be exposed for `fleetctl`:

- `/api/setup`
- `/api/*/setup`
- `/api/*/fleet/*`

## MDM features

### macOS

If you would like to use Fleet's macOS MDM features, the following endpoints need to be exposed:

- `/mdm/apple/scep`: Allows hosts to obtain a SCEP certificate.
- `/api/mdm/acme/*`: Allows hosts to obtain an ACME certificate (required if Hardware Attestation is enabled)
- `/mdm/apple/mdm`: Allows hosts to reach the server using the MDM protocol.
- `/api/mdm/apple/enroll`: If you use automatic enrollment, allows hosts to get an enrollment profile.
- `/enroll`, `/api/*/fleet/enrollment_profiles/ota`, and `/api/*/fleet/ota_enrollment`: Allows end users to turn on MDM from the **My device** page or with an enrollment link (over-the-air enrollment). If the fleet requires [IdP authentication](https://fleetdm.com/guides/setup-experience#require-idp-authentication), the `/mdm/sso` endpoints below are also required.
- `/api/*/fleet/device/*`: Provides end users access to their **My device** page.
  - This page is where they turn on MDM, rotate their disk encryption key, and use other features. For more information on these API endpoints see the [API documentation for device-authenticated routes](https://github.com/fleetdm/fleet/blob/main/docs/Contributing/reference/api-for-contributors.md#device-authenticated-routes).
- `/mdm/sso`, `/api/*/fleet/mdm/sso`, `/mdm/sso/callback`, `/api/*/fleet/mdm/sso/callback`, and `/assets/*`: If you use automatic enrollment and you require [IdP authentication](https://fleetdm.com/guides/setup-experience#require-idp-authentication) during out-of-the-box macOS setup, allows end users to authenticate with your IdP.
- `/api/*/fleet/setup_experience/eula/*`: If you use automatic enrollment and you require that the end user agrees to an [End User License Agreement (EULA)](https://fleetdm.com/guides/setup-experience#end-user-license-agreement-eula) during out-of-the-box macOS setup, allows end user to see the EULA.
- `/api/*/fleet/bootstrap`: If you use automatic enrollment and you install a [bootstrap package](https://fleetdm.com/guides/setup-experience#bootstrap-package) during out-of-the-box macOS setup, installs the bootstrap package.
- `/api/mdm/apple/psso/*` and `/.well-known/apple-app-site-association`: If you use Fleet's Platform SSO extension (not a third-party extension provided by your IdP), allows macOS hosts to authenticate for user provisioning and password syncing.

> The `/mdm/apple/scep` and `/mdm/apple/mdm` endpoints are outside of the `/api` path because they
> are not RESTful and are not intended for use by API clients or browsers.

### Windows

If you would like to use Fleet's Windows MDM features, the following endpoints need to be exposed:

- `/api/mdm/microsoft/management`: Allows host to get MDM commands and profiles once the host.
  - See the [Mobile Device Management Protocol specification](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mdm/33769a92-ac31-47ef-ae7b-dc8501f7104f).
- `/api/mdm/microsoft/discovery`: Allows hosts to get information from the MDM server.
  - See the [section 3.1 on the MS-MDE2 specification](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mde2/2681fd76-1997-4557-8963-cf656ab8d887) for more details.
- `/api/mdm/microsoft/policy`: Delivers the enrollment policies required to issue identity certificates to hosts.
  - See the [section 3.3 on the MS-MDE2 specification](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-xcep/08ec4475-32c2-457d-8c27-5a176660a210) for more details.
- `/api/mdm/microsoft/enroll`: Delivers WS-Trust X.509v3 Token Enrollment (MS-WSTEP) functionality.
  - See the [section 3.4 on the MS-MDE2 specification](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-wstep/4766a85d-0d18-4fa1-a51f-e5cb98b752ea) for more details.
- `/api/mdm/microsoft/tos`: Presents end users with the Terms of Service agreement during out-of-the-box Windows setup. Required for automatic enrollment.

If you use the [Windows zero-touch setup](https://fleetdm.com/guides/windows-zero-touch-without-entra-or-autopilot), the following endpoints also need to be exposed:

- `/mdm/sso`, `/api/*/fleet/mdm/sso`, `/mdm/sso/callback`, `/api/*/fleet/mdm/sso/callback`, and `/assets/*`: Allows end users to authenticate with your IdP at the Windows sign-in screen.
- `/api/fleet/orbit/*`: Allows fleetd to get its zero-touch setup instructions and report when setup is complete.
- `/device/*` and `/api/*/fleet/device/*`: Allows the setup progress screen (the **My device** page) to load.

### iOS and iPadOS

If you would like to use Fleet's iOS/iPadOS MDM features, the following endpoints need to be exposed:

- `/enroll`: Allows end users to access the enrollment page on which they download an enrollment profile to enroll their iOS/iPadOS host.
- `/api/*/fleet/enrollment_profiles/ota`:  Allows hosts to download an enrollment profile.
- `/api/*/fleet/ota_enrollment`: Allows hosts to complete over-the-air (OTA) profile enrollment.
- `/api/*/fleet/software/titles/*/in_house_app`: Allows deloying in-house (`.ipa`) apps.

If you use [Account-driven User Enrollment](https://fleetdm.com/guides/enroll-personal-byod-ios-ipad-hosts-with-managed-apple-account#basic-article) for personal iPhones and iPads (BYOD), the following endpoints also need to be exposed:

- `/api/mdm/apple/account_driven_enroll` and `/api/mdm/apple/account_driven_enroll/*`: Allows hosts to complete enrollment using a Managed Apple Account.
- `/mdm/apple/account_driven_enroll/sso`, `/mdm/apple/account_driven_enroll/sso/*`: Allows SSO authentication to complete during Account-driven user enrollment.
- `/mdm/apple/service_discovery` and `/mdm/apple/service_discovery/*`: The endpoints registered with Apple Business service discovery for Account-driven User Enrollment.

### Android

If you would like to use Fleet's Android features, the following endpoints need to be exposed:

- `/enroll`: Allows end users to access the enrollment page where they select a link to enroll their Android host.
- `/api/*/fleet/android_enterprise/enrollment_token`: Allows Fleet to receive the [Android Management API enrollment token](https://developers.google.com/android/management/reference/rest/v1/enterprises.enrollmentTokens/get).
- `/api/*/fleet/android_enterprise/pubsub`: Allows Fleet to receive enrollment and status report [notifications from the Android Management API](https://developers.google.com/android/management/reference/rest/v1/enterprises).
- `/api/fleetd/*`: Allows deploying certificates for [connecting end users to Wi-Fi/VPN](https://fleetdm.com/guides/connect-end-user-to-wifi-with-certificate#basic-article).

## Conditional access: Google

If you would like Fleet to automatically mark company-owned iOS and iPadOS hosts as managed in Google ([Conditional access: Google](https://fleetdm.com/guides/google-conditional-access-integration)), the following endpoint needs to be exposed to fleetdm.com:

- `/api/*/fleet/google_conditional_access/*`: Allows fleetdm.com to tell Fleet which device in Google a host is, after the end user signs in to Google. Fleet then marks the host as managed in Google.

The **Self-service** web clip, where the end user's Google sign-in starts, also needs `/device/*`, `/assets/*`, and `/api/*/fleet/device/*` exposed.

Android hosts don't need an endpoint for this. Fleet finds them in Google by itself.

## Conditional access: Microsoft Entra on iOS and iPadOS

If you would like Fleet to report iOS and iPadOS hosts to Microsoft Entra ([Conditional access: Entra](https://fleetdm.com/guides/entra-conditional-access-integration)), the following endpoint needs to be exposed to fleetdm.com:

- `/api/*/fleet/microsoft_conditional_access/*`: Allows fleetdm.com to send Fleet the host's Entra device ID after the end user signs in to Microsoft.

The **Self-service** web clip, where the end user's Microsoft sign-in starts, also needs `/device/*`, `/assets/*`, and `/api/*/fleet/device/*` exposed.

## Vanta

If you would like to [connect Fleet to Vanta](https://fleetdm.com/guides/connect-fleet-to-vanta), the following endpoints need to be exposed to fleetdm.com:

- `/api/v1/fleet/me` and `/api/v1/fleet/config`: Allows fleetdm.com to verify the API token when you connect your Fleet instance.
- `/api/v1/fleet/users`: Allows fleetdm.com to read your Fleet users every hour.
- `/api/v1/fleet/hosts` and `/api/v1/fleet/hosts/*`: Allows fleetdm.com to read your hosts every hour.

Vanta never connects to your Fleet server. All requests come from fleetdm.com, which then sends the data to Vanta.

To limit exposure, allow only `GET` requests on these paths. Every request needs the token of the API-only user you created for Vanta, so limit that user to these five endpoints.

## SCEP proxy

If you would like to use Fleet as a SCEP proxy, the following endpoint needs to be exposed:

- `/mdm/scep/proxy/*`: Allows hosts to obtain a SCEP certificate from a configured SCEP server.

## Advanced

The `/api/*/fleet/*` endpoints accessed by the fleetd agent can use mTLS with the certificate provided via the `--fleet-tls-client-certificate` flag in the `fleetctl package` command.

The `/mdm/apple/mdm` and `/api/mdm/apple/enroll` endpoints can use mTLS with the SCEP certificate issued by the Fleet server.

These endpoints don't use mTLS:
- `/mdm/apple/scep`
- `/api/mdm/microsoft/discovery`
- `/api/mdm/microsoft/policy`
- `/api/mdm/microsoft/enroll`
- `/api/mdm/microsoft/management`
- `/api/mdm/microsoft/tos`

For macOS and Windows, the MDM client on the host will send the client certificate in a header. The Fleet server always does additional verification of this certificate.

<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="mike-j-thomas">
<meta name="authorFullName" value="Mike Thomas">
<meta name="publishedOn" value="2023-11-13">
<meta name="articleTitle" value="Which API endpoints to expose to the public internet?">
