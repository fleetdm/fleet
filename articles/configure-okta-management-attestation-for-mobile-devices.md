# Configure Okta management attestation for mobile devices with Fleet

When an app sign-in policy requires a managed device, Okta checks whether the targeted iOS or Android device holds a key that matches one you generate in the Okta Admin Console and set in Fleet's managed app configuration. This guide shows you how to configure Okta management attestation with Fleet for iOS and Android so Okta marks your enrolled devices as managed. You can then use that status to build authentication policies that restrict app sign-ins to devices you manage.

On iOS, attestation pairs with Okta FastPass and the Credential SSO extension, so users on managed devices get passwordless, phishing-resistant single sign-on.

## Prerequisites

Check these before you start:

- Fleet with MDM turned on and configured for the platforms you'll manage (iOS, iPadOS, and Android).
- Admin access to the Okta Admin Console.
- For iOS: Volume Purchasing (VPP) connected in Fleet so you can add Okta Verify. See [install App Store apps](https://fleetdm.com/guides/install-app-store-apps).
- Your Fleet enrollment URL and enroll secret.

> **Note:** The secret key is generated per platform. Create a separate app hint in Okta for iOS and for Android.

## Configure iOS devices

### Create the platform in Okta

1. In the Admin Console, go to **Security > Device integrations**.
2. Click the **Management attestation** tab.
3. Click **Create app hint**.
4. For the platform, select **iOS**.
5. Under **Secret key**, select **Use new secret key** to have Okta generate one, or **Use existing secret key** to enter your own. Copy the **Secret key value** and save it securely to use later in Fleet.
6. For **Device management provider**, enter `Fleet`. Okta limits this field to 20 characters.
7. For **Enrollment link**, enter `https://<your-fleet-url>/enroll?enroll_secret=<your-enrollment-token>&byod=true`, replacing the values with your own.
8. Under **Trust this app hint for management attestation?**, select **Yes, trust this app hint for Management Attestation now**, then click **Save**.

> **Note:** Some Okta orgs still use the older layout. There, click the **Endpoint management** tab, click **Add platform**, select **iOS**, and click **Next** before you configure the secret key.

> **Warning:** The secret key value is shown only once. If you generate a new secret key later, update your Fleet app configuration with the new key or attestation will fail.

### Add the managed app configuration in Fleet

Okta Verify uses managed app configuration to pass the secret key that marks the device as managed.

1. Select the fleet to configure.
2. Add Okta Verify as a VPP app. See [install App Store apps](https://fleetdm.com/guides/install-app-store-apps).
3. Open the app details. Under **Library**, select the latest version of the app, then click the pencil icon to edit the app configuration.
4. Under **Configuration**, paste the following block:

```xml
<dict>
  <key>OktaVerify.UDID</key>
  <string>$FLEET_VAR_HOST_UUID</string>
  <key>managementHint</key>
  <string>$FLEET_SECRET_OKTA_IOS_MANAGEMENT_HINT</string>
  <key>OktaVerify.OrgUrl</key>
  <string>your-okta-url</string>
</dict>
```

This example stores the secret key as a [custom variable](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles) named `OKTA_IOS_MANAGEMENT_HINT`, so the key stays out of your GitOps repository. Anyone with the key can make a device appear managed to Okta.

> **Note:** GitOps doesn't upload custom variables that are only used in app configurations yet ([coming soon](https://github.com/fleetdm/fleet/issues/61515)). Add the variable in **Controls > Variables**, or with `PUT /api/v1/fleet/spec/secret_variables` if GitOps mode is on, before you add the configuration. If the variable is missing, Okta Verify receives the literal `$FLEET_SECRET_` text and attestation fails.

Other keys for configuring Okta Verify are available depending on your enrollment type. See Okta's [managed app configurations for iOS](https://help.okta.com/oie/en-us/content/topics/identity-engine/devices/managed-app-configs-ios.htm). If the app configuration changes, Fleet will automatically redeploy the application.

### Configure iOS with GitOps

Create the configuration file, then reference its path from your app's YAML:

```yaml
- app_store_id: "490179405"
  platform: ios
  setup_experience: true
  auto_update_enabled: true
  configuration:
    path: ../lib/software/okta-verify-config.xml
```

## Configure Android devices

The steps for Android are mostly the same as for iOS. Create a new app hint for Android in the Okta Admin Console, following the platform steps above and selecting **Android** in place of iOS.

In Fleet, use the following configuration payload for Okta Verify:

```json
{
  "managedConfiguration": {
    "domainName": "your-okta-url",
    "managementHint": "your-okta-secret-key",
    "OktaVerify.SerialNumber": "$FLEET_VAR_HOST_HARDWARE_SERIAL"
  }
}
```

> **Note:** Android app configurations don't support custom variables yet ([coming soon](https://github.com/fleetdm/fleet/issues/55612)), so the secret key is stored in plain text. Keep it out of public repositories.

Other keys are available for the Android payload. See Okta's [managed app configurations for Android](https://help.okta.com/oie/en-us/content/topics/identity-engine/devices/managed-app-configs-android.htm) and Fleet's [Variables](https://fleetdm.com/guides/fleet-variables) guide.

## Considerations when deploying to iOS

- On iOS, Account-driven User Enrollment supports only one instance of an app bundle on a device at a time. Apple does not allow MDM to take over management of an already-installed app. Users will need to delete and reinstall to receive the management payload.
- The whole device will be marked as managed in Okta, not only the work partition. This will allow users to access applications outside of the work profile. Consult with your SaaS vendors regarding specific controls per app. This limitation does not exist on Android.

## Further reading

- [Custom variables](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles)
- [Variables](https://fleetdm.com/guides/fleet-variables)
- [Install App Store apps](https://fleetdm.com/guides/install-app-store-apps)

<meta name="articleTitle" value="Configure Okta management attestation for mobile devices with Fleet">
<meta name="authorFullName" value="Harrison Ravazzolo">
<meta name="authorGitHubUsername" value="harrisonravazzolo">
<meta name="publishedOn" value="2026-10-19">
<meta name="category" value="guides">
<meta name="description" value="Configure Okta management attestation with Fleet so Okta marks your enrolled iOS and Android devices as managed.">
