# Deploy Zscaler Client Connector with Fleet

Zscaler Client Connector isn't published to Homebrew or winget, so it isn't available as a Fleet-maintained app. Instead, add the installers from your Zscaler tenant to Fleet as custom packages, along with the configuration that lets them install without user prompts. When you're done, Zscaler Client Connector installs silently on macOS and Windows hosts, skips the enrollment page, and stays installed.

This guide covers the core install, Zscaler's root certificate for SSL inspection, and the traffic Zscaler must leave alone so Fleet keeps managing your hosts. Optional Zscaler features, like Endpoint DLP and anti-tampering, need extra configuration profiles. Zscaler's documentation for each feature lists the settings they need.

## Prerequisites

- Fleet Premium.
- For macOS: [Apple MDM turned on](https://fleetdm.com/guides/apple-mdm-setup) in Fleet.
- A Zscaler Admin Console account with access to the Client Connector App Store.
- Your Zscaler cloud name (for example, `zscalertwo`) and the user domain from your identity provider's SAML NameID (for example, `example.com`).
- For GitOps: a [Fleet GitOps repo](https://fleetdm.com/docs/configuration/yaml-files).

## Download the installers

1. In the Zscaler Admin Console, go to **Infrastructure > Client Connector > App Store**.
2. On the **New Releases** tab, select **macOS** and download the `.pkg` file.
3. Select **Windows** and download the `.msi` file.

> **Note:** On the **New Releases** tab, make sure the build you downloaded is enabled. When Client Connector updates itself, Zscaler only offers enabled builds. If your build is disabled, hosts can end up on a different version than the one you deployed.

## Keep Fleet and Apple traffic out of Zscaler

Set this up before you deploy Zscaler Client Connector. If Zscaler inspects traffic to Fleet or Apple, hosts stop checking in and stop getting MDM commands. Apple services reject connections that use SSL inspection. The osquery process that fleetd runs trusts only the certificates bundled with fleetd, not the System keychain. So inspected connections from osquery to your Fleet server fail, even when the host trusts Zscaler's root certificate.

In the Zscaler Admin Console:

1. In your SSL inspection policy, add a **Do Not Inspect** rule for:
   - Your Fleet server (for example, `fleet.example.com`) and `updates.fleetdm.com`, where fleetd gets its updates.
   - The Apple device setup and device management hosts in Apple's [Use Apple products on enterprise networks](https://support.apple.com/en-us/101555), including `albert.apple.com`, `.push.apple.com`, `deviceenrollment.apple.com`, `deviceservices-external.apple.com`, `mdmenrollment.apple.com`, `iprofiles.apple.com`, `gdmf.apple.com`, and `identity.apple.com`. If you use Apple Business, also add `.business.apple.com`, `axm-adm-enroll.apple.com`, `axm-adm-mdm.apple.com`, and `axm-adm-scep.apple.com`.
2. Allow outbound TCP 443, 2197, and 5223 to `17.0.0.0/8` for Apple Push Notification service (APNs). Learn more in Apple's [APNs network requirements](https://support.apple.com/en-us/102266).
3. If you use Z-Tunnel 2.0, add `17.0.0.0/8` and your Fleet server's IP address to the app profile's **Destination Exclusions**. This keeps the traffic out of the tunnel. Use IP addresses, not hostnames: in route-based mode, hostname exclusions may not take effect.

> **Note:** If your Fleet server's IP address can change, for example behind a cloud load balancer, update the exclusion when it does.

## Add the macOS configuration profiles

Add the profiles before you add the macOS package. If Zscaler Client Connector installs before the profiles arrive, users are asked to approve the system extension, and the app opens to its enrollment page instead of your sign-in page.

### Allow the system extension and login items

Save this as `zscaler-client-connector-extensions.mobileconfig`. It allows Zscaler's system extensions (Zscaler's team ID is `PCBCQZJ7S7`) and adds a managed login items rule so users can't turn off Zscaler's background items:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>PayloadContent</key>
  <array>
    <dict>
      <key>PayloadType</key>
      <string>com.apple.system-extension-policy</string>
      <key>PayloadIdentifier</key>
      <string>com.example.zscaler.system-extension-policy</string>
      <key>PayloadUUID</key>
      <string>6A1D3E62-8C0B-4B0E-9F27-3E5D1B0C7A41</string>
      <key>PayloadVersion</key>
      <integer>1</integer>
      <key>AllowUserOverrides</key>
      <false/>
      <key>AllowedTeamIdentifiers</key>
      <array>
        <string>PCBCQZJ7S7</string>
      </array>
    </dict>
    <dict>
      <key>PayloadType</key>
      <string>com.apple.servicemanagement</string>
      <key>PayloadIdentifier</key>
      <string>com.example.zscaler.servicemanagement</string>
      <key>PayloadUUID</key>
      <string>0F4C8B1E-2D7A-4C55-8E3B-9A6F1D2C4B7E</string>
      <key>PayloadVersion</key>
      <integer>1</integer>
      <key>Rules</key>
      <array>
        <dict>
          <key>RuleType</key>
          <string>TeamIdentifier</string>
          <key>RuleValue</key>
          <string>PCBCQZJ7S7</string>
          <key>Comment</key>
          <string>Zscaler</string>
        </dict>
      </array>
    </dict>
  </array>
  <key>PayloadDisplayName</key>
  <string>Zscaler Client Connector extensions</string>
  <key>PayloadIdentifier</key>
  <string>com.example.zscaler.extensions</string>
  <key>PayloadType</key>
  <string>Configuration</string>
  <key>PayloadUUID</key>
  <string>B3E7A9D4-5C21-4F8E-A6B0-7D1E2F3C4A59</string>
  <key>PayloadVersion</key>
  <integer>1</integer>
</dict>
</plist>
```

### Optional: Add a VPN payload for packet filter or transparent proxy mode

Skip this step if you use Z-Tunnel 2.0 in route-based mode. That mode doesn't load Zscaler's network extensions and doesn't need a VPN payload.

If you use packet filter-based or transparent proxy-based interception, create a separate profile with a VPN payload for the matching extension. Use these settings from Zscaler:

- **VPN type:** Custom SSL
- **Identifier:** `com.zscaler.zscaler`
- **Server:** `Zscaler server`
- **Provider bundle identifier:** `com.zscaler.zscaler.pktfilter` for packet filter mode, or `com.zscaler.zscaler.TRPTunnel` for transparent proxy mode
- **Provider type:** Packet-tunnel for packet filter mode, or App-proxy for transparent proxy mode
- **Designated requirement:** `identifier "<provider bundle identifier>" and anchor apple generic`

Also turn on the option that keeps users from disabling on-demand VPN.

### Set the install parameters

On macOS, Zscaler Client Connector reads its install parameters from the `com.zscaler.installparams` preference domain. Save this as `zscaler-client-connector-install-parameters.mobileconfig`, and replace `zscalertwo` and `example.com` with your cloud name and user domain:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>PayloadContent</key>
  <array>
    <dict>
      <key>PayloadType</key>
      <string>com.zscaler.installparams</string>
      <key>PayloadIdentifier</key>
      <string>com.example.zscaler.installparams</string>
      <key>PayloadUUID</key>
      <string>C8D2F6A1-3B4E-4D7C-9E05-1A2B3C4D5E6F</string>
      <key>PayloadVersion</key>
      <integer>1</integer>
      <key>installation-parameters</key>
      <dict>
        <key>cloudName</key>
        <string>zscalertwo</string>
        <key>userDomain</key>
        <string>example.com</string>
        <key>launchTray</key>
        <string>1</string>
      </dict>
    </dict>
  </array>
  <key>PayloadDisplayName</key>
  <string>Zscaler Client Connector install parameters</string>
  <key>PayloadIdentifier</key>
  <string>com.example.zscaler.installparams.profile</string>
  <key>PayloadType</key>
  <string>Configuration</string>
  <key>PayloadUUID</key>
  <string>D4E5F6A7-B8C9-4D0E-8F1A-2B3C4D5E6F70</string>
  <key>PayloadVersion</key>
  <integer>1</integer>
</dict>
</plist>
```

Zscaler expects every value as a string, including `1` and `0`. To add other options, like `policyToken` and `strictEnforcement`, see Zscaler's [supported parameters for macOS](https://help.zscaler.com/zscaler-client-connector/supported-parameters-zscaler-client-connector-macos).

> **Note:** To keep a policy token out of your repo, store it as a [custom variable](https://fleetdm.com/guides/secrets-in-scripts-and-configuration-profiles) and set `policyToken` to `$FLEET_SECRET_ZSCALER_POLICY_TOKEN`. Fleet replaces the variable when it sends the profile to the host.

> **Warning:** Zscaler Client Connector reads the install parameters each time its service starts. If the profile reaches a host after the app, the parameters may not take effect until you restart the service or reinstall. [Add the macOS package](#add-the-macos-package) shows how to hold the install until the profiles are on the host.

### Optional: Trust Zscaler's root certificate

If you use Zscaler SSL inspection, hosts must trust Zscaler's root certificate before the tunnel starts inspecting traffic. Otherwise, inspected HTTPS connections fail with certificate errors, often right after the user's first sign-in.

1. In the Zscaler Admin Console, go to **Internet Access > Resources > SSL Intermediate Certificate**. Edit the Zscaler intermediate CA and, under **Root Certificate**, select **Download**. Zscaler downloads `ZscalerRootCerts.zip`. Unzip it to get the root certificates. If your organization uses its own intermediate CA for inspection, use that CA's root instead.
2. Add each root certificate to a `com.apple.security.root` payload in a configuration profile, and upload it with the other Zscaler profiles. To check the certificate before you upload it, run `openssl x509 -in ZscalerRootCA.crt -noout -subject -fingerprint -sha256`.

> **Note:** The profile adds the certificate to the System keychain. Developer tools that ship their own CA bundles, like Node.js, Python, Java, Docker, and Homebrew's `curl` and `git`, don't read the System keychain. Configure the certificate in each tool (for example, with `NODE_EXTRA_CA_CERTS` or `REQUESTS_CA_BUNDLE`), or add a Do Not Inspect rule for the hosts those tools reach.

### Optional: Sign in with Microsoft Entra ID single sign-on

If your hosts use the Microsoft Enterprise SSO plug-in or Platform SSO, Zscaler Client Connector can sign users in without asking for a password. This works when Zscaler uses Entra ID as its identity provider and `userDomain` matches your Entra ID domain.

The plug-in only signs in apps on its allowlist. In your existing `com.apple.extensiblesso` payload, add `com.zscaler.` to `AppPrefixAllowList` in `ExtensionData`. The value is one comma-separated string, so add it to the end of any prefixes you already allow (for example, `com.example.,com.zscaler.`). Learn more in Microsoft's [Enterprise SSO plug-in docs](https://learn.microsoft.com/en-us/entra/identity-platform/apple-sso-plugin).

### Upload the profiles

1. In Fleet, go to **Controls > OS settings > Configuration profiles** and select your fleet.
2. Select **Add profile** and upload `zscaler-client-connector-extensions.mobileconfig`.
3. Repeat step 2 for `zscaler-client-connector-install-parameters.mobileconfig` and any optional profiles you created.

## Add the macOS package

1. Go to **Software** and select your fleet.
2. Select **Add software > Custom package** and upload the `.pkg` file.
3. Turn on **Deploy** to install Zscaler Client Connector on every host in the fleet that doesn't have it. Fleet creates a policy that checks for the app and installs it on hosts that fail.
4. Select **Add software**.
5. Go to **Policies**, open the policy Fleet created, and replace its query with this one. Fleet only installs software when the policy fails. This query passes until both Zscaler profiles are on the host, so the install waits for them:

   ```sql
   SELECT 1 WHERE (
     SELECT COUNT(*) FROM macos_profiles
     WHERE identifier IN ('com.example.zscaler.extensions', 'com.example.zscaler.installparams.profile')
   ) < 2
   OR EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = 'com.zscaler.zscaler');
   ```

   If you changed the top-level `PayloadIdentifier` in either profile, use your identifiers instead.

6. Save the policy.

The default install script works as is, since the install parameters come from the configuration profile.

> **Note:** The Zscaler `.pkg` also includes an uninstaller app, `com.zscaler.installer.uninstall`. The query above checks for `com.zscaler.zscaler`, so it doesn't matter which bundle ID Fleet picked from the package.

## Add the Windows package

On Windows, pass the install parameters as MSI properties in the install script.

1. Go to **Software** and select your fleet.
2. Select **Add software > Custom package** and upload the `.msi` file.
3. Turn on **Deploy**.
4. Select **Advanced options** and replace the install script with this one. Replace `zscalertwo` and `example.com` with your cloud name and user domain:

   ```powershell
   $logFile = "${env:TEMP}/fleet-install-software.log"

   # 3010 and 1641 mean the install succeeded but needs a reboot.
   $successCodes = @(0, 3010, 1641)

   try {

   $installProcess = Start-Process msiexec.exe `
     -ArgumentList "/quiet /norestart /lv `"${logFile}`" /i `"${env:INSTALLER_PATH}`" CLOUDNAME=zscalertwo USERDOMAIN=example.com" `
     -PassThru -Verb RunAs -Wait

   Get-Content $logFile -Tail 500

   if ($successCodes -contains $installProcess.ExitCode) {
     Exit 0
   }

   Exit $installProcess.ExitCode

   } catch {
     Write-Host "Error: $_"
     Exit 1
   }
   ```

5. Select **Add software**.

For more properties, like `POLICYTOKEN` and `STRICTENFORCEMENT`, see Zscaler's [supported parameters for Windows](https://help.zscaler.com/zscaler-client-connector/supported-parameters-zscaler-client-connector-windows). Use the MSI names, which are all caps.

> **Warning:** Custom variables (`$FLEET_SECRET_*`) aren't supported in install scripts for `.msi` packages. Any policy token you add here is stored in the script as plain text and visible to anyone who can view the software in Fleet.

> **Note:** Windows only reads MSI properties during install. To change them later, update the install script and reinstall Zscaler Client Connector.

## Deploy with GitOps

Skip this section if you manage Fleet in the UI.

Zscaler's installers download from the Admin Console, which requires a sign-in, so Fleet can't download them itself. Add each installer to Fleet first, in the Fleet UI or with the [API](https://fleetdm.com/docs/rest-api/rest-api#add-package), and reference it in GitOps by its SHA-256 hash. To get the hash, run `shasum -a 256` on the installer.

> **Note:** If you'd rather have Fleet download the installers, host them somewhere Fleet can reach without signing in, like an S3 bucket, and use `url` instead of `hash_sha256`.

1. Save the two `.mobileconfig` files from [Add the macOS configuration profiles](#add-the-macos-configuration-profiles) in your repo, for example in `lib/macos/configuration-profiles/`.
2. Save the Windows install script from [Add the Windows package](#add-the-windows-package) as `lib/windows/scripts/zscaler-client-connector-install.ps1`.
3. Create `lib/macos/software/zscaler-client-connector.package.yml`:

   ```yaml
   - hash_sha256: 0000000000000000000000000000000000000000000000000000000000000000
   ```

   Replace the hash with your macOS installer's hash.

4. Create `lib/windows/software/zscaler-client-connector.package.yml`:

   ```yaml
   - hash_sha256: 0000000000000000000000000000000000000000000000000000000000000000
     install_script:
       path: ../scripts/zscaler-client-connector-install.ps1
   ```

   Replace the hash with your Windows installer's hash.

5. In your fleet's YAML file (for example, `fleets/workstations.yml`), add the profiles, packages, and a policy for each platform that installs Zscaler Client Connector when it's missing:

   ```yaml
   controls:
     apple_settings:
       configuration_profiles:
         - path: ../lib/macos/configuration-profiles/zscaler-client-connector-extensions.mobileconfig
         - path: ../lib/macos/configuration-profiles/zscaler-client-connector-install-parameters.mobileconfig

   software:
     packages:
       - path: ../lib/macos/software/zscaler-client-connector.package.yml
       - path: ../lib/windows/software/zscaler-client-connector.package.yml

   policies:
     - name: macOS - Zscaler Client Connector installed
       # Passes until both Zscaler profiles are on the host, so the install waits for them.
       query: |
         SELECT 1 WHERE (
           SELECT COUNT(*) FROM macos_profiles
           WHERE identifier IN ('com.example.zscaler.extensions', 'com.example.zscaler.installparams.profile')
         ) < 2
         OR EXISTS (SELECT 1 FROM apps WHERE bundle_identifier = 'com.zscaler.zscaler');
       platform: darwin
       install_software:
         package_path: ../lib/macos/software/zscaler-client-connector.package.yml
     - name: Windows - Zscaler Client Connector installed
       query: SELECT 1 FROM programs WHERE name = 'Zscaler' AND publisher = 'Zscaler Inc.';
       platform: windows
       install_software:
         package_path: ../lib/windows/software/zscaler-client-connector.package.yml
   ```

6. Merge the change.

On macOS, Zscaler Client Connector installs to `/Applications/Zscaler/Zscaler.app` with the bundle ID `com.zscaler.zscaler`. On Windows, it shows up in installed programs as `Zscaler`, published by `Zscaler Inc.`.

If you created any optional profiles, add their paths under `configuration_profiles` too.

## Handle updates

Zscaler Client Connector can update itself. In the Zscaler Admin Console, go to **Infrastructure > Client Connector > App Store** and configure the update settings. You can choose which version hosts update to and roll out new versions in phases. Learn more in [Zscaler's App Store docs](https://help.zscaler.com/zscaler-client-connector/about-zscaler-client-connector-app-store).

Letting Zscaler handle updates works well alongside Fleet. The install policies only check that the app is installed, not which version, so Fleet won't reinstall an older version over a newer one.

Fleet still installs its own copy of the installer on new hosts, so keep that copy current:

- **GitOps:** Add the new installer to Fleet, update `hash_sha256` in the package YAML file, and merge the change. If you host the installers yourself and use `url`, update the URL or replace the file it points to.
- **Fleet UI:** On the software's details page, select **Edit** next to the package and upload the new installer.

## Optional: Report hosts where the tunnel is down

Quitting the Zscaler app doesn't stop the tunnel, and the Zscaler service reopens the app within seconds. Signing out of Zscaler Client Connector does stop it. To find signed-out macOS hosts, add a policy that fails when the tunnel isn't running. Don't turn on automatic install for it.

In the Fleet UI, go to **Policies**, select **Add policy**, and use this query:

```sql
SELECT 1 FROM processes WHERE name = 'ZscalerTunnel';
```

With GitOps, add it to your fleet's YAML file:

```yaml
- name: macOS - Zscaler tunnel running
  query: SELECT 1 FROM processes WHERE name = 'ZscalerTunnel';
  platform: darwin
```

Keep the install policy checking only for the app. If it also checked the tunnel, Fleet would reinstall Zscaler Client Connector every time a user signs out.

## Verify

1. In Fleet, go to **Hosts** and select a host in the fleet.
2. On the **Software** tab, confirm Zscaler Client Connector is installed.
3. On macOS hosts, select **OS settings** and confirm both Zscaler profiles show as **Verified**.
4. On the host, open Zscaler Client Connector. It opens to your identity provider's sign-in page, not the Zscaler enrollment page that asks for a domain.
5. On macOS, open **System Settings > General > Login Items & Extensions**. Zscaler's extensions are allowed, and the user wasn't asked to approve them.
6. After Zscaler Client Connector connects, go back to the host in Fleet and select **Refetch**. The host's details update within a few minutes. On macOS hosts, any pending profiles also show as **Verified**.
7. If you added Destination Exclusions, run `route -n get <fleet-server-ip>` on the host. The `interface` is the host's network interface (for example, `en0`), not a `utun` tunnel interface.
8. If you added a root certificate profile, run `security find-certificate -a -c "Zscaler Root CA" /Library/Keychains/System.keychain` on the host. The command prints the certificate.
9. If you set up Entra ID single sign-on, sign out of Zscaler Client Connector and sign in again. The user isn't asked for a password. In the SSO extension's log, a request for `com.zscaler.zscaler` is followed by `Executing without UI`. The log is in `~/Library/Containers/com.microsoft.CompanyPortalMac.ssoextension/Data/Library/Caches/Logs/Microsoft/SSOExtension/`.

## Troubleshoot

**macOS asks the user to allow a system extension**

The extensions profile didn't reach the host before the install. Check that the profile shows as **Verified** on the host's **OS settings**. The system extension is approved once the profile installs, so you don't need to reinstall the app.

**The app asks the user for a domain or cloud**

The install parameters didn't reach Zscaler Client Connector. On macOS, check that the install parameters profile is **Verified**, then restart the Zscaler service with `sudo launchctl kickstart -k system/com.zscaler.service`. If it still asks, reinstall Zscaler Client Connector. On Windows, check the install script for typos in `CLOUDNAME` and `USERDOMAIN`, then reinstall.

**Hosts stop checking in or getting profiles after Zscaler connects**

Zscaler is inspecting traffic to Fleet or Apple. Check your Do Not Inspect rules, firewall settings, and Destination Exclusions against [Keep Fleet and Apple traffic out of Zscaler](#keep-fleet-and-apple-traffic-out-of-zscaler).

**GitOps fails to add the package**

If you use `hash_sha256`, confirm the installer was added to Fleet and the hash matches it. If you use `url`, confirm the link works in a private browser window without signing in.

## Further reading

- [Deploy software](https://fleetdm.com/guides/deploy-software-packages)
- [Automatically install software](https://fleetdm.com/guides/automatic-software-install-in-fleet)
- [Custom OS settings](https://fleetdm.com/guides/custom-os-settings)
- [Zscaler Client Connector: supported parameters for macOS](https://help.zscaler.com/zscaler-client-connector/supported-parameters-zscaler-client-connector-macos)
- [Zscaler Client Connector: supported parameters for Windows](https://help.zscaler.com/zscaler-client-connector/supported-parameters-zscaler-client-connector-windows)
- [Zscaler Client Connector: install options for MSI](https://help.zscaler.com/zscaler-client-connector/customizing-zscaler-client-connector-install-options-msi)

<meta name="articleTitle" value="Deploy Zscaler Client Connector with Fleet">
<meta name="authorFullName" value="Kitzy">
<meta name="authorGitHubUsername" value="kitzy">
<meta name="publishedOn" value="2026-11-20">
<meta name="category" value="guides">
<meta name="description" value="Install Zscaler Client Connector on macOS and Windows with Fleet, including install parameters and the profiles macOS needs.">
