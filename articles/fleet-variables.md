# Variables

_Available in Fleet Premium_

Variables let you use one script, configuration profile, or managed app configuration across many hosts. Fleet fills in the right value for each host.

Fleet has three types of variables:

- [Built-in variables](#built-in-variables) (`$FLEET_VAR_`): values Fleet already knows, like the host's serial number or the end user's IdP username.
- [Custom variables](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles) (`$FLEET_SECRET_`): values you define once and share across all hosts, like an API token. Fleet hides their values in the UI and API.
- [Custom host vitals](https://fleetdm.com/guides/custom-host-vitals) (`$FLEET_HOST_VITAL_`): fields you define, with a different value for each host, like an asset tag.

Each type works in different places. Learn more in [Where variables work](#where-variables-work).

For macOS configuration profiles, you can also use any of Apple's [built-in variables](https://support.apple.com/en-my/guide/deployment/dep04666af94/1/web/1.0) in [Automated Certificate Management Environment (ACME)](https://developer.apple.com/documentation/devicemanagement/acmecertificate), [Simple Certificate Enrolment Protocol (SCEP)](https://developer.apple.com/documentation/devicemanagement/scep), or [VPN](https://developer.apple.com/documentation/devicemanagement/vpn) payloads.

Scripts use a variable's current value each time they run. When a value changes, Fleet resends the configuration profiles and managed app configurations that use it. Resending Windows profiles when a custom variable changes is [coming soon](https://github.com/fleetdm/fleet/issues/44852).

## Built-in variables

| Name | Scripts | Configuration profiles | Managed app configuration | Description |
|---|---|---|---|---|
| <span style="display: inline-block; min-width: 240px;">`$FLEET_VAR_HOST_END_USER_IDP_USERNAME`</span> | macOS, Windows, Linux | macOS, iOS, iPadOS, Windows, Android | iOS, iPadOS, and Android | Host's IdP username (e.g. "user@example.com"). When this changes, Fleet will automatically resend the profile. |
| `$FLEET_VAR_HOST_END_USER_IDP_FULL_NAME` | macOS, Windows, Linux | macOS, iOS, iPadOS, Windows, Android | iOS, iPadOS, and Android | Host's IdP full name. When this changes, Fleet will automatically resend the profile. |
| `$FLEET_VAR_HOST_END_USER_IDP_USERNAME_LOCAL_PART` | macOS, Windows, Linux | macOS, iOS, iPadOS, Windows, Android | iOS, iPadOS, and Android | Local part of the email (e.g. john from john@example.com). When this changes, Fleet will automatically resend the profile. |
| `$FLEET_VAR_HOST_END_USER_IDP_GROUPS` | macOS, Windows, Linux | macOS, iOS, iPadOS, Windows, Android | iOS, iPadOS, and Android | Comma separated IdP groups that host belongs to. When these change, Fleet will automatically resend the profile. |
| `$FLEET_VAR_HOST_END_USER_IDP_DEPARTMENT` | macOS, Windows, Linux | macOS, iOS, iPadOS, Windows, Android | iOS, iPadOS, and Android | Host's IdP department. When this changes, Fleet will automatically resend the profile. |
| `$FLEET_VAR_HOST_END_USER_IDP_EXTERNAL_ID` | macOS, Windows, Linux | macOS, iOS, iPadOS, Windows, Android | iOS, iPadOS, and Android | Host's IdP immutable user ID, ingested via SCIM as `externalId` (e.g. an Entra ID object ID). Unlike the IdP username, this doesn't change when the user is renamed. When this changes, Fleet will automatically resend the profile. |
| `$FLEET_VAR_HOST_HARDWARE_SERIAL` | macOS, Windows, Linux | macOS, iOS, iPadOS, Windows, Android | iOS, iPadOS, and Android | Host's hardware serial number. For personal (BYOD) iOS, iPadOS, and Android hosts enrolled with a Managed Apple Account or a work profile, this is the enrollment ID. |
| `$FLEET_VAR_HOST_UUID` | macOS, Windows, Linux | macOS, iOS, iPadOS, Windows, Android | iOS, iPadOS, and Android | Host's hardware UUID. For personal (BYOD) iOS, iPadOS, and Android hosts enrolled with a Managed Apple Account or a work profile, this is the enrollment ID. For company-owned Android hosts, this is an ID that Fleet generates from the device's brand and serial number. |
| `$FLEET_VAR_HOST_PLATFORM` | macOS, Windows, Linux | macOS, iOS, iPadOS, Windows, Android | iOS, iPadOS, and Android | Host's platform. Values are `"macos"`, `"ios"`, `"ipados"`, and `"windows"`, and `"android"`. |
| `$FLEET_VAR_CUSTOM_SCEP_CHALLENGE_<CA_NAME>` | None | macOS, iOS, iPadOS, Windows | None | Fleet-managed one-time challenge password used during SCEP certificate configuration profile deployment. `<CA_NAME>` should be replaced with name of the custom SCEP certificate authority configured in **Settings > Integrations > Certificate authorities**. |
| `$FLEET_VAR_CUSTOM_SCEP_PROXY_URL_<CA_NAME>` | None | macOS, iOS, iPadOS, Windows | None | Fleet-managed SCEP proxy endpoint URL used during SCEP certificate configuration profile deployment. |
| `$FLEET_VAR_CERTIFICATE_RENEWAL_ID`          | None | None | macOS, iOS, iPadOS, Windows | Fleet-managed ID that's required to automatically renew certificates. The ID must be specified in the Organizational Unit (OU) field in the configuration profile, or in the `Subject` of SCEP or ACME credential asset data hosted by Fleet. In some use cases, like Okta, which drops the OU, it can go in the Common Name (CN) instead. |
| `$FLEET_VAR_DIGICERT_PASSWORD_<CA_NAME>` | None | macOS, iOS, iPadOS | None | Fleet-managed password required to decode the base64-encoded certificate data issued by a specified DigiCert certificate authority during PKCS12 profile deployment. `<CA_NAME>` should be replaced with name of the DigiCert certificate authority configured in **Settings > Integrations > Certificate authorities**. |
| `$FLEET_VAR_DIGICERT_DATA_<CA_NAME>` | None | macOS, iOS, iPadOS | None | Fleet-managed base64-encoded certificate data issued by a specified DigiCert certificate authority during PKCS12 profile deployment. `<CA_NAME>` should be replaced with name of the DigiCert certificate authority configured in **Settings > Integrations > Certificate authorities**. |
| `$FLEET_VAR_EJBCA_PASSWORD_<CA_NAME>` | None | macOS, iOS, iPadOS | None | Fleet-managed password required to decode the base64-encoded certificate data issued by a specified EJBCA certificate authority during PKCS12 profile deployment. `<CA_NAME>` should be replaced with name of the EJBCA certificate authority configured in **Settings > Integrations > Certificate authorities**. |
| `$FLEET_VAR_EJBCA_DATA_<CA_NAME>` | None | macOS, iOS, iPadOS | None | Fleet-managed base64-encoded certificate data issued by a specified EJBCA certificate authority during PKCS12 profile deployment. `<CA_NAME>` should be replaced with name of the EJBCA certificate authority configured in **Settings > Integrations > Certificate authorities**. |
| `$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID` | None | Windows | None | ID used for SCEP configuration profile on Windows. It must be included in the `<LocURI>` field. |
| `$FLEET_VAR_SMALLSTEP_SCEP_CHALLENGE_<CA_NAME>` | None | macOS, iOS, iPadOS | None | Fleet-managed one-time Smallstep challenge password used during SCEP certificate configuration profile deployment. `<CA_NAME>` should be replaced with name of the Smallstep certificate authority configured in **Settings > Integrations > Certificate authorities**. |
| `$FLEET_VAR_SMALLSTEP_SCEP_PROXY_URL_<CA_NAME>` | None | macOS, iOS, iPadOS | None | Fleet-managed Smallstep SCEP proxy endpoint URL used during SCEP certificate configuration profile deployment. |
| `$FLEET_VAR_NDES_SCEP_CHALLENGE` | macOS, Windows, Linux | macOS, iOS, iPadOS, Windows | None | Fleet-managed one-time NDES challenge password used during SCEP certificate configuration profile deployment. |
| `$FLEET_VAR_NDES_SCEP_PROXY_URL` | None | macOS, iOS, iPadOS, Windows | None | Fleet-managed NDES SCEP proxy endpoint URL used during SCEP certificate configuration profile deployment. |
| `$FLEET_VAR_PSSO_DEVICE_REGISTRATION_TOKEN` | None | macOS | None | Fleet-managed, per-host registration token for [Platform SSO with Fleet's SSO extension](https://fleetdm.com/guides/deploying-apple-account-provisioning-with-fleet). It's only allowed in the `RegistrationToken` key of a Fleet SSO extension payload. |
| `$FLEET_VAR_CONDITIONAL_ACCESS_SCEP_URL` | None | macOS, Windows | None | Fleet's conditional access SCEP endpoint URL, used in the certificate profile for [Okta conditional access](https://fleetdm.com/guides/okta-conditional-access-integration). It must be the whole value of the SCEP payload's `URL` field (macOS) or the `ServerURL` field (Windows). The profile must also include `$FLEET_VAR_CERTIFICATE_RENEWAL_ID`. |
| `$FLEET_VAR_CONDITIONAL_ACCESS_SCEP_CHALLENGE` | None | macOS, Windows | None | Fleet-managed one-time challenge for [Okta conditional access](https://fleetdm.com/guides/okta-conditional-access-integration). Fleet creates it for each host when it sends the profile, and it only works for that host. It must be the whole value of the SCEP payload's `Challenge` field (macOS) or the `Challenge` field (Windows). The profile must also include `$FLEET_VAR_CONDITIONAL_ACCESS_SCEP_URL`. |



If certificate authority (CA) variables (ex. `$FLEET_VAR_DIGICERT_DATA_<CA_NAME>`) don't exist, GitOps dry runs will succeed but GitOps runs will fail.

> Profiles that use IdP variables will trigger a resend when the IdP user is removed from the host, but will fail sending a new profile due to missing variables, leaving the old one on the device. Once the host has a new IdP user it will be resent again with fresh values.

> The host vital and IdP variables listed above are also accepted in the DigiCert CA fields `certificate_common_name`, `certificate_seat_id`, and `certificate_user_principal_names` in `org_settings.certificate_authorities.digicert[]`, and in the EJBCA CA fields `certificate_common_name`, `username_template`, and `certificate_user_principal_names` in `org_settings.certificate_authorities.ejbca[]` (Apple hosts only). When these values change, or when the CA fields are edited, Fleet reissues the certificate.

> If Fleet can't fill in a variable in an app's managed configuration, Fleet doesn't send the app or its configuration to that host. Learn more in the [App Store apps guide](https://fleetdm.com/guides/install-app-store-apps#variables).

> The NDES, custom SCEP, and Smallstep variables above also work in the data of a SCEP credential asset (`com.apple.asset.credential.scep`) hosted by Fleet. Learn more in the [certificates guide](https://fleetdm.com/guides/connect-end-user-to-wifi-with-certificate#deliver-certificates-with-declarations-ddm).

## Where variables work

| Where | Built-in variables (`$FLEET_VAR_`) | Custom variables (`$FLEET_SECRET_`) | Custom host vitals (`$FLEET_HOST_VITAL_`) |
|---|---|---|---|
| [Scripts](https://fleetdm.com/guides/scripts) (macOS, Windows, and Linux), including software install, post-install, and uninstall scripts, and setup experience scripts | ✅ (only `$FLEET_VAR_HOST_*` and `$FLEET_VAR_NDES_SCEP_CHALLENGE`) | ✅ | ✅ |
| Apple (macOS, iOS, and iPadOS) configuration profiles | ✅ (only `$FLEET_VAR_HOST_*` in declarations (`.json`)) | ✅ (not in `PayloadDisplayName`) | ✅ (not in certificate authority payloads) |
| Apple [asset data hosted by Fleet](https://fleetdm.com/guides/custom-os-settings#assets-code-com-apple-asset-code) (`.json`) | ✅ (only `$FLEET_VAR_HOST_*` and `$FLEET_VAR_CERTIFICATE_RENEWAL_ID`. Certificate authority variables only in `com.apple.asset.credential.scep` data) | ✅ | ❌ |
| Windows configuration profiles (`.xml`) | ✅ | ✅ | ✅ |
| Android configuration profiles (`.json`) | ✅ (only `$FLEET_VAR_HOST_*`) | ❌ | ✅ |
| iOS and iPadOS [managed app configuration](https://fleetdm.com/guides/install-app-store-apps#managed-configuration) | ✅ (only `$FLEET_VAR_HOST_*`) | ✅ | ❌ ([coming soon](https://github.com/fleetdm/fleet/issues/59460)) |
| Android [managed app configuration](https://fleetdm.com/guides/install-app-store-apps#managed-configuration) | ✅ (only `$FLEET_VAR_HOST_*`) | ❌ | ✅ |
| [Host name templates](https://fleetdm.com/guides/rename-hosts-with-a-naming-template) (macOS, iOS, and iPadOS) | ✅ (only `$FLEET_VAR_HOST_*`) | ✅ | ✅ |
| DigiCert and EJBCA certificate authority fields | ✅ (only `$FLEET_VAR_HOST_*`) | ❌ | ❌ |

`$FLEET_VAR_HOST_*` are the host and IdP variables: `$FLEET_VAR_HOST_HARDWARE_SERIAL`, `$FLEET_VAR_HOST_UUID`, `$FLEET_VAR_HOST_PLATFORM`, and the `$FLEET_VAR_HOST_END_USER_IDP_*` variables.

Fleet shows an error when you save a script, profile, or configuration that uses a variable where it isn't supported, with two exceptions. Fleet doesn't block custom host vitals in iOS and iPadOS managed app configurations, or custom variables in Android configuration profiles and managed app configurations. In these places, Fleet sends the variable to the host as written, without its value.

If you use a custom variable that doesn't exist in an iOS or iPadOS managed app configuration, Fleet doesn't show an error when you save it. Instead, Fleet sends the variable to the host as written, without a value. Validation is [coming soon](https://github.com/fleetdm/fleet/issues/56700).


<meta name="category" value="guides">
<meta name="authorGitHubUsername" value="marko-lisica">
<meta name="authorFullName" value="Marko Lisica">
<meta name="publishedOn" value="2026-04-08">
<meta name="articleTitle" value="Variables">
<meta name="description" value="Use variables to add IdP or host data to scripts, configuration profiles, or managed app configs for device-specific settings.">
