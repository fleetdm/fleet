# Require a security key for Fleet Desktop with Okta

When you turn on [single sign-on (SSO) for Fleet Desktop](https://fleetdm.com/guides/fleet-desktop#single-sign-on-sso), end users sign in through your identity provider (IdP) before they see the **My device** page. This guide shows how to set up Okta so that sign-in requires a phishing-resistant method: a hardware security key (like a YubiKey), a passkey, or Okta FastPass. It covers Okta only.

## Prerequisites

- Fleet Premium, version 5.2.0 or later.
- The [Fleet Desktop app](https://fleetdm.com/guides/fleet-desktop#deploy-fleet-desktop) on your end users' Macs, version 1.7.0 or later. Older versions run the sign-in inside the app's window, where security keys and passkeys don't work.
- An Okta admin account that can create apps and edit authenticators and authentication policies.
- A security key, like a YubiKey, or a passkey for each end user.

## Step 1: Create the SAML app in Okta

Follow the [Okta steps in the single sign-on guide](https://fleetdm.com/docs/deploy/single-sign-on-sso#okta) to create a SAML app for end users:

- **Single sign-on URL:** `https://<your_fleet_url>/api/v1/fleet/mdm/sso/callback`
- **Audience URI (SP Entity ID):** a unique identifier, for example `fleet-end-users`. You'll enter the same value in Fleet.

> **Note:** If you already use [end user authentication](https://fleetdm.com/guides/setup-experience#end-user-authentication) during setup experience, Fleet Desktop uses the same app. Skip to step 2.

Assign the end users who use Fleet Desktop to the app. Then copy the **Metadata URL** from the app's **Sign On** tab.

## Step 2: Turn on passkeys in Okta

Okta calls security keys and passkeys "Passkey (FIDO2 WebAuthn)".

1. In the Okta Admin Console, go to **Security > Authenticators**.
2. On the **Setup** tab, check that **Passkey (FIDO2 WebAuthn)** is listed. If it isn't, select **Add authenticator**, choose it, and select **Add**.
3. On the **Enrollment** tab, edit the policy that applies to your end users. Set **Passkey (FIDO2 WebAuthn)** to **Optional** or **Required**.

![Okta enrollment policy with Passkey (FIDO2 WebAuthn) set to Optional](../website/assets/images/articles/okta-passkey-enrollment-policy-1020x1207@2x.png)

## Step 3: End users enroll their security key

Ask end users to enroll their security key or passkey in Okta before you turn on the rule in step 4. Each end user does this once.

1. Sign in to the Okta End-User Dashboard.
2. Open your profile menu and select **Settings**.
3. Under **Security Methods**, find **Passkey** and select **Set up**.
4. macOS offers to save the passkey to iCloud Keychain. To use a YubiKey instead, select **More Options**, then select **Use Security key** and **Continue**. Follow the prompts to finish with the security key.

![macOS dialog with Use Security key selected](../website/assets/images/articles/macos-passkey-use-security-key-484x397@2x.png)

![Okta End-User Dashboard settings with an enrolled YubiKey](../website/assets/images/articles/okta-end-user-security-methods-yubikey-1160x742@2x.png)

End users who skip this step are asked to set up a security method the first time they sign in. They choose **Passkey**, select **Set up**, and follow the same macOS prompts.

![Okta asking an end user to set up a security method at sign-in](../website/assets/images/articles/okta-set-up-security-methods-at-sign-in-402x667@2x.png)

## Step 4: Require a phishing-resistant method for the app

Create an authentication policy that only applies to the Fleet app, so your other Okta apps aren't affected.

> **Note:** If you use [end user authentication](https://fleetdm.com/guides/setup-experience#end-user-authentication) during setup experience, this rule applies there too, because it uses the same Okta app. End users who haven't enrolled a security key are asked to set one up when they sign in, so make sure new end users have their key when they set up their device.

1. Go to **Security > Authentication Policies** and select the **App sign-in** tab.
2. Select **Add a policy**, name it (for example, "Fleet Desktop"), and select **Save**.
3. In the new policy, select **Add rule** and set:
   - **User must authenticate with:** **Possession factor**.
   - **Possession factor constraints:** check **Phishing resistant**. Optionally, also check **Require user interaction** and select **Any interaction**, so the end user has to touch the security key.
   - **Prompt for authentication:** **Every time user signs in to resource**.
   - **Authentication methods:** if you use [end user authentication](https://fleetdm.com/guides/setup-experience#end-user-authentication) during setup experience, select **Allow specific authentication methods** and **Passkey (FIDO2 WebAuthn)**. This turns off Okta FastPass, which [doesn't work reliably during enrollment](https://fleetdm.com/guides/setup-experience#okta-fastpass-during-end-user-authentication).

   ![Okta rule that requires a phishing-resistant possession factor](../website/assets/images/articles/okta-rule-phishing-resistant-possession-factor-934x976@2x.png)

   ![Okta rule set to prompt for authentication every time the user signs in](../website/assets/images/articles/okta-rule-prompt-every-sign-in-942x432@2x.png)

4. Select **Save**. On the **Sign-in rules** tab, make sure the new rule is above the policy's catch-all rule.
5. On the policy's **Apps** tab, select **Add app** and add the SAML app from step 1.

   ![Okta authentication policy with the Fleet SAML app assigned](../website/assets/images/articles/okta-policy-apps-tab-713x507@2x.png)

> **Note:** **Phishing resistant** allows security keys, passkeys, and Okta FastPass. It doesn't allow Okta Verify push or one-time codes. To use FastPass, end users need Okta Verify set up on the same Mac. At sign-in, they select **Verify with something else**, then **Use Okta FastPass**. Without **Every time user signs in to resource**, Okta can reuse an existing session and skip the security key.

## Step 5: Turn on SSO for Fleet Desktop

1. In Fleet, go to **Settings > Integrations > Authentication (SSO) > End users**.
2. Enter an **Identity provider name** (for example, "Okta"), the **Entity ID** from step 1, and the **Metadata URL**. Select **Save**.
3. Go to **Settings > Organization settings > Fleet Desktop**.
4. Under **End user authentication**, select **Single sign-on (SSO)** and select **Save**.

To use GitOps instead, set `mdm.end_user_authentication` and [`fleet_desktop.sso_enabled`](https://fleetdm.com/docs/configuration/yaml-files#fleet-desktop) in your YAML files.

## Verify

1. On a Mac with the Fleet Desktop app, open the app.
2. When macOS asks whether Fleet Desktop can use your Fleet server's domain to sign in, select **Continue**.
3. In the sign-in window, sign in to Okta with the security key.
4. The sign-in window closes and the app shows the **My device** page.

## Troubleshooting

**Okta offers an Okta Verify push, a one-time code, or a password instead of the security key.** The rule from step 4 isn't applied. Check that the SAML app is on the policy's **Apps** tab, that **Phishing resistant** is checked, and that the rule is above the catch-all rule. If Okta offers Okta FastPass, the rule is working. FastPass is also phishing-resistant.

**The sign-in opens inside the Fleet Desktop window and the security key doesn't work.** Update the Fleet Desktop app and the Fleet server to the versions in [Prerequisites](#prerequisites).

**The app shows "Sign in again" right away.** Check that `fleet_desktop.alternative_browser_host` is empty, or uses the same host name as your Fleet server URL. Fleet Desktop SSO requires the **My device** page and the SSO callback on the same host.

## Further reading

- [Fleet Desktop](https://fleetdm.com/guides/fleet-desktop)
- [Single sign-on (SSO)](https://fleetdm.com/docs/deploy/single-sign-on-sso)

<meta name="articleTitle" value="Require a security key for Fleet Desktop with Okta">
<meta name="authorFullName" value="Nicolas Ulmete">
<meta name="authorGitHubUsername" value="nulmete">
<meta name="publishedOn" value="2026-12-29">
<meta name="category" value="guides">
<meta name="description" value="Set up Okta so end users sign in to the Fleet Desktop app with a hardware security key, like a YubiKey, or a passkey.">
