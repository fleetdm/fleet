# Deploy certificates to connect end users to third-party tools

_Available in Fleet Premium_

Fleet can help your end users connect to third-party tools like Wi-Fi or VPN by deploying certificates from your certificate authority (CA). Currently, these are supported platforms for each CA:
- [Okta](#okta): macOS, iOS, iPadOS, and Windows
- [DigiCert](#digicert): macOS, iOS, and iPadOS
- [EJBCA](#ejbca): macOS, iOS, and iPadOS
- [Microsoft NDES](#microsoft-ndes): macOS, iOS, iPadOS and Windows
- [Smallstep](#smallstep): macOS, iOS, and iPadOS
- [SecureW2](#securew-2): macOS, iOS, and iPadOS
- [Hydrant](#hydrant): Linux
- [Google CAS](#google-cas): Linux
- [Any SCEP (Simple Certificate Enrollment Protocol) CA](#any-scep-simple-certificate-enrollment-protocol-ca): macOS, Windows, iOS, iPadOS, and Android
- [Any EST (Enrollment over Secure Transport) CA](#any-est-enrollment-over-secure-transport-ca): Linux

Fleet will automatically renew certificates on Apple (macOS, iOS, iPadOS), Windows, and Android hosts before expiration. Learn more in the [Renewal section](#renewal).

To automatically connect Apple (macOS, iOS, iPadOS) hosts to Wi-Fi without end user action, in the Wi-Fi payload, set the `PayloadCertificateAnchorUUID` ([Apple docs](https://developer.apple.com/documentation/devicemanagement/wifi/eapclientconfiguration-data.dictionary#:~:text=PayloadCertificateAnchorUUID)) to the certificate payloads UUID.

To deploy certificates on a self-hosted Fleet instance, you'll need to configure a [server private key](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-private-key).

## Okta

The following steps show how to deploy SCEP certificates from Okta's certificate authority (CA).

The steps below are for generating a certificate with a dynamic SCEP challenge. To deploy certificates with a static challenge, follow this [separate guide](https://fleetdm.com/guides/deploying-okta-platform-sso-with-fleet#option-2-static-scep-challenge).

### Step 1: Create the Okta CA and collect configuration details

1. In Okta, head to **Security > Device integrations** and on the **Endpoint management** tab, select **Add platform**.

2. Select **Desktop (Windows and macOS only)** then select **Next**.

3. On the **Add device management platform** page, select the following options:
   - **Use Okta as Certificate Authority**.
   - **Dynamic SCEP URL** and verify that **Generic** is selected.

4. Select **Generate**.

5. Copy the **Password** to a secure location (e.g., 1Password or some other secure secrets vault) then select **Save**.

6. Copy the **URLs** and the **Username** as well. (You will be pasting these values into the Fleet CA configuration.)

### Step 2: Connect Fleet to Okta's CA

1. In Fleet, head to **Settings > Integrations > Certificate authorities**.

2. Select the **Add CA** button and select **Dynamic SCEP - Okta CA or Microsoft Network Device Enrollment Service (NDES)** in the dropdown. (Okta uses NDES under the hood.)

3. Enter the **SCEP URL**, **Admin URL** (The Okta label for **Admin URL** is **Challenge URL**), **Username**, and **Password** into the labeled fields. (The Username should have been generated in Okta during Step 1.)

4. Select **Add CA**: the Okta CA named **"NDES"** will appear in a table in the Fleet UI. (Values can be edited by clicking the pencil icon if needed.)

### Step 3: Add SCEP configuration profile to Fleet

1. Create a [configuration profile](https://fleetdm.com/guides/custom-os-settings) with the SCEP payload:

- For the `Challenge` key / value, use `$FLEET_VAR_NDES_SCEP_CHALLENGE` (See: Fleet's [Built-in variables](https://fleetdm.com/guides/fleet-variables)).
- Key usage determines the certificate type:
  - Per [Apple's documentation](https://developer.apple.com/documentation/devicemanagement/scep/payloadcontent-data.dictionary), this value **can** be set to:
    - 1 (signature), 4 (encryption), but **not** 5 (signature & encryption).
    - For this use case, the value should be set to 1.
- Key size determines the length of the encryption key:
  - Possible values:
    - 1024 (default), 2048, 4096
- For the `CN` key / value, what's added depends on what the certificate will be used for.
  - Using variables means that the certificates can be unique per host (see example below and Apple's [Use payload variables](https://support.apple.com/guide/profile-manager/use-payload-variables-mdm53kqu8903/mac) and Fleet's [Built-in variables](https://fleetdm.com/guides/fleet-variables) documentation).
- Add `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` to the `CN` value so Fleet can [renew](#renewal) the certificate. For most certificate authorities, this variable goes in the `OU`. Okta is different: it keeps only the CN from the certificate request and drops the OU, so the variable must go in the `CN`.
- For the `URL` key / value, use `$FLEET_VAR_NDES_SCEP_PROXY_URL`.

#### Example configuration profile

```
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>PayloadContent</key>
    <array>
        <dict>
            <key>PayloadContent</key>
            <dict>
                <key>AllowAllAppsAccess</key>
                <true/>
                <key>Challenge</key>
                <string>$FLEET_VAR_NDES_SCEP_CHALLENGE</string>
                <key>Key Usage</key>
                <integer>1</integer>
                <key>Keysize</key>
                <integer>2048</integer>
                <key>Subject</key>
                <array>
                    <array>
                        <array>
                            <string>CN</string>
                            <string>$FLEET_VAR_HOST_END_USER_IDP_USERNAME %HardwareUUID% $FLEET_VAR_CERTIFICATE_RENEWAL_ID</string>
                        </array>
                    </array>
                </array>
                <key>URL</key>
                <string>$FLEET_VAR_NDES_SCEP_PROXY_URL</string>
            </dict>
            <key>PayloadDisplayName</key>
            <string>SCEP</string>
            <key>PayloadIdentifier</key>
            <string>com.apple.security.scep.ZZZZZZZZ-CEF2-43D9-XXXX-42FC2FE9CF3D</string>
            <key>PayloadType</key>
            <string>com.apple.security.scep</string>
            <key>PayloadUUID</key>
            <string>ZZZZZZZZ-CEF2-43D9-XXXX-42FC2FE9CF3D</string>
            <key>PayloadVersion</key>
            <integer>1</integer>
        </dict>
    </array>
    <key>PayloadDisplayName</key>
    <string>Okta CA SCEP (Dynamic)</string>
    <key>PayloadIdentifier</key>
    <string>com.okta.device.access.dynamic.YYYYYYYY-A4FD-4B06-BBBB-556CCE0914C5</string>
    <key>PayloadRemovalDisallowed</key>
    <true/>
    <key>PayloadType</key>
    <string>Configuration</string>
    <key>PayloadUUID</key>
    <string>YYYYYYYY-A4FD-4B06-BBBB-556CCE0914C5</string>
    <key>PayloadVersion</key>
    <integer>1</integer>
</dict>
</plist>
```

2. In Fleet, go to **Controls > OS settings > Configuration profiles** to upload the .mobileconfig file you've created.

3. Verify the profile. When it is delivered to your hosts, Fleet replaces the variables with the specified values. If something fails, errors appear on each host's **Host details > Controls** tab.

4. A valid Configuration Profile will deploy certificates from the Okta CA to your hosts in the System keychain. On macOS, use Spotlight to search for "Keychain Access" to check.

## DigiCert

The following steps show how to deploy DigiCert certificates.

### Step 1: Create a service user in DigiCert

1. Log in to [DigiCert One](https://one.digicert.com/).

2. Create a [new service user](https://one.digicert.com/account/access/service-user/role-service-user-create), under the "DigiCert ONE Manager access" dropdown, select "Trust Lifecycle."

3. On the next page, assign the **User and certificate manager** and **Certificate profile manager** roles.
> For further information, see [DigiCert's instructions for creating a service user](https://docs.digicert.com/en/platform-overview/manage-your-accounts/account-manager/users-and-access/service-users/create-a-service-user.html).

### Step 2: Create certificate profile in DigiCert

1. In DigiCert [Trust Lifecycle Manager](https://one.digicert.com/mpki/dashboard), select **Policies > Certificate profiles** from the main menu. Then select **Create profile from template** and select **Generic Device Certificate** from the list.

2. Add a friendly **Profile name** (e.g., "Fleet - Wi-Fi authentication").

3. Select your **Business unit** and **Issuing CA**.

4. Select **REST API** from **Enrollment method**. Then select **3rd party app** from the **Authentication method** dropdown and select **Next**.

5. Configure the certificate expiration. At most organizations, this is set to 90 days.

6. In the **Flow options** section, make sure that **Allow duplicate certificates** is checked.
7. In the **Subject DN and SAN fields** section, add **Common name** and **Other name (UPN)**. Fleet checks the UPN in every certificate request, so the CSR must include one.
   - For **Common name**, select **REST request** from **Source for the field's value** dropdown and check **Required**. 
   - For **Other name (UPN)**, select **REST Request** and check both **Required** and **Multiple**. 
   - Organizations usually use the device's serial number or the user's email. Fleet variables (covered in the next step) can be used to replace these variables with the actual values before the certificate is delivered to a device.

8. Click **Next** and leave the default options.

### Step 3: Connect Fleet to DigiCert

1. In Fleet, head to **Settings > Integrations > Certificate authorities**.

2. Select **Add CA** and then choose **DigiCert** in the dropdown.

3. Add a **Name** for your certificate authority. Best practice is all caps snake case (for example, "WIFI_AUTHENTICATION"). This name is used later as a variable name in a configuration profile. Each CA needs a unique name (case-insensitive).

4. If you're using DigiCert One's cloud offering, keep the default **URL**. If you're using a self-hosted (on-prem) DigiCert One, update the URL to match the one you use to log in to your DigiCert One.

5. In **API token**, paste your DigiCert server user's API token (from step 1).

6. In **Profile GUID**, paste your DigiCert One certificate profile GUID (from step 2). To find your GUID, open the profile in DigiCert and copy **GUID** from the [Certificate profiles](https://one.digicert.com/mpki/policies/profiles) page.

7. In **CN**, **UPN**, and **Certificate seat ID**, enter fixed values or any of the [supported variables](https://fleetdm.com/guides/fleet-variables). Most organizations use the host's serial number or end user's email to deliver a certificate that's unique to the host.

8. Select **Add CA**. Your DigiCert certificate authority (CA) should appear in your list of CAs in Fleet.

### Step 4: Add PKCS12 configuration profile to Fleet

1. Copy the example configuration profile below and save it as a `.mobileconfig` file. 

<details>
<summary>Example configuration profile</summary>
   
```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
    <dict>
        <key>PayloadContent</key>
        <array>
            <dict>
                <key>Password</key>
                <string>$FLEET_VAR_DIGICERT_PASSWORD_{CA_NAME}</string>
                <key>PayloadContent</key>
                <data>$FLEET_VAR_DIGICERT_DATA_{CA_NAME}</data>
                <key>PayloadDisplayName</key>
                <string>CertificatePKCS12</string>
                <key>PayloadIdentifier</key>
                <string>com.fleetdm.pkcs12</string>
                <key>PayloadType</key>
                <string>com.apple.security.pkcs12</string>
                <key>PayloadUUID</key>
                <string>ee86cfcb-2409-42c2-9394-1f8113412e04</string>
                <key>PayloadVersion</key>
                <integer>1</integer>
            </dict>
        </array>
        <key>PayloadDisplayName</key>
        <string>DigiCert profile</string>
        <key>PayloadIdentifier</key>
        <string>TopPayloadIdentifier</string>
        <key>PayloadType</key>
        <string>Configuration</string>
        <key>PayloadUUID</key>
        <string>TopPayloadUUID</string>
        <key>PayloadVersion</key>
        <integer>1</integer>
    </dict>
</plist>
```
</details>

>  - For `Password`, use `$FLEET_VAR_DIGICERT_PASSWORD_{CA_NAME}`.
>  - For `Data`, use `$FLEET_VAR_DIGICERT_DATA_{CA_NAME}`.

2. In the profile, replace `{CA_NAME}` with the name you created in step 3. For example, if the name of the CA is "WIFI_AUTHENTICATION", the variables will look like `$FLEET_VAR_DIGICERT_PASSWORD_WIFI_AUTHENTICATION` and `$FLEET_VAR_DIGICERT_DATA_WIFI_AUTHENTICATION`.

3. In Fleet, head to **Controls > OS settings > Configuration profiles** and add the configuration profile to deploy certificates to your hosts.

When Fleet delivers the profile to your hosts, Fleet will replace the variables. If something goes wrong, errors will appear on each host's **Host details > Controls**.

### Additional DigiCert details:
- Each DigiCert device type seat (license) can have multiple certificates only if they have the same CN and seat ID. If a new certificate has a different CN, a new DigiCert license is required.
- If the value for any variable used in step 3 above changes, Fleet will resend the profile. This means that if you use a variable like `$FLEET_VAR_HOST_END_USER_IDP_USERNAME` for CN or seat ID, and the variable's value changes, Fleet will get a new certificate and create a new seat in DigiCert. This will add a new DigiCert license. If you want to revoke a license in DigiCert, head to [**Trust Lifecycle Manager > Account > Seats**](https://one.digicert.com/mpki/account/seats) and remove the seat.
- DigiCert seats aren't automatically revoked when hosts are deleted in Fleet. To revoke a license, ask the team that owns DigiCert to follow the instructions above.


## EJBCA

The following steps show how to deploy certificates from [EJBCA](https://www.ejbca.org/).

### Step 1: Prepare EJBCA

1. In EJBCA, enable the **REST Certificate Management** protocol. If you want Fleet to also check your certificate profile name when you add the CA, enable **REST Certificate Management V2** as well.
2. Create a certificate profile and an end entity profile for the certificates that Fleet requests. The end entity profile must list the certificate profile and include a **CN** subject DN field. If you'll use a user principal name (UPN), add the **UPN** subject alternative name field. The certificate profile must be allowed to use your CA.
3. Create a client certificate for Fleet and export it as a PKCS#12 (`.p12`) file with a password. Fleet uses it to authenticate to EJBCA's REST API with mutual TLS.
4. Create a role in EJBCA and add the client certificate as a member of it. For example, match the **CA** that issued the certificate and its common name (**CN**). EJBCA uses this to find the role when Fleet connects. Then add these access rules to the role (open the role's **Access Rules**, switch to **Advanced Mode**, and select **Allow** next to each path):
   - `/administrator/`
   - `/ca/<CA name>/`
   - `/ca_functionality/create_certificate/`
   - `/ra_functionality/create_end_entity/` and `/ra_functionality/edit_end_entity/`
   - `/endentityprofilesrules/<end entity profile>/create_end_entity/` and `/endentityprofilesrules/<end entity profile>/edit_end_entity/`
5. If the HTTPS certificate of your EJBCA server isn't signed by a public CA, export the root CA certificate in PEM format, and any intermediate CA certificates that EJBCA doesn't send during the TLS handshake. You'll add them to Fleet as the trust CA bundle.
6. Note your EJBCA **CA name** (for example, "ManagementCA"), **certificate profile name**, and **end entity profile name**.

> For testing, you can instead add the client certificate as a member of EJBCA's built-in **Super Administrator Role**. It allows everything in EJBCA, so use a role with only the rules above in production.

> Without the `edit_end_entity` rules, the first certificate for a host succeeds, but Fleet can't get a new one for the same host later. Fleet requests a new certificate when you edit the CA or when a variable's value changes.

### Step 2: Connect Fleet to EJBCA

1. In Fleet, head to **Settings > Integrations > Certificate authorities**.
2. Select **Add CA** and then choose **EJBCA** in the dropdown.
3. Add a **Name** for your certificate authority. Best practice is all caps snake case (for example, "WIFI_AUTHENTICATION"). This name is used later as a variable name in a configuration profile. Each CA needs a unique name (case-insensitive).
4. In **URL**, enter the URL of your EJBCA instance (for example, "https://ejbca.example.com:8443"). It must start with `https://`.
5. In **Client certificate**, upload the `.p12` file from step 1, and enter its password in **Client certificate password**.
6. If your EJBCA server needs it, paste the CA certificates (PEM) from step 1 in **Trust CA bundle**. The order doesn't matter. If you leave it empty, Fleet trusts public CAs.
7. In **CA name**, **Certificate profile name**, and **End entity profile name**, enter the names you noted in step 1.
8. In **Certificate common name (CN)**, enter the CN for the certificates. You can use [built-in variables](https://fleetdm.com/guides/fleet-variables), like `$FLEET_VAR_HOST_HARDWARE_SERIAL`.
9. Optionally, in **End entity username**, enter the username of the end entity that EJBCA creates for each host. If you leave it empty, Fleet uses the CN.
10. Optionally, in **User principal name (UPN)**, enter the UPN to add to the certificate's Subject Alternative Name (SAN).
11. Select **Add CA**. Fleet checks that EJBCA accepts the client certificate and knows the CA. Your EJBCA certificate authority (CA) should appear in your list of CAs in Fleet, with the date that the client certificate expires.

### Step 3: Add PKCS12 configuration profile to Fleet

1. Copy the example configuration profile below and save it as a `.mobileconfig` file.

<details>
<summary>Example configuration profile</summary>

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
    <dict>
        <key>PayloadContent</key>
        <array>
            <dict>
                <key>Password</key>
                <string>$FLEET_VAR_EJBCA_PASSWORD_{CA_NAME}</string>
                <key>PayloadContent</key>
                <data>$FLEET_VAR_EJBCA_DATA_{CA_NAME}</data>
                <key>PayloadDisplayName</key>
                <string>CertificatePKCS12</string>
                <key>PayloadIdentifier</key>
                <string>com.fleetdm.pkcs12</string>
                <key>PayloadType</key>
                <string>com.apple.security.pkcs12</string>
                <key>PayloadUUID</key>
                <string>ee86cfcb-2409-42c2-9394-1f8113412e04</string>
                <key>PayloadVersion</key>
                <integer>1</integer>
            </dict>
        </array>
        <key>PayloadDisplayName</key>
        <string>EJBCA profile</string>
        <key>PayloadIdentifier</key>
        <string>TopPayloadIdentifier</string>
        <key>PayloadType</key>
        <string>Configuration</string>
        <key>PayloadUUID</key>
        <string>TopPayloadUUID</string>
        <key>PayloadVersion</key>
        <integer>1</integer>
    </dict>
</plist>
```
   
</details>

>  - For `Password`, use `$FLEET_VAR_EJBCA_PASSWORD_{CA_NAME}`.
>  - For `Data`, use `$FLEET_VAR_EJBCA_DATA_{CA_NAME}`.

2. In the profile, replace `{CA_NAME}` with the name you created in step 2. For example, if the name of the CA is "WIFI_AUTHENTICATION", the variables will look like `$FLEET_VAR_EJBCA_PASSWORD_WIFI_AUTHENTICATION` and `$FLEET_VAR_EJBCA_DATA_WIFI_AUTHENTICATION`.

3. In Fleet, head to **Controls > OS settings > Configuration profiles** and add the configuration profile to deploy certificates to your hosts.

When Fleet delivers the profile to your hosts, Fleet will replace the variables. If something goes wrong, errors will appear on each host's **Host details > Controls**.

### Additional EJBCA details:
- Fleet creates a key for each host, sends EJBCA a certificate signing request, and delivers the certificate and key to the host in the PKCS#12 payload. EJBCA creates an end entity for each host, with the username you set (or the CN).
- If you edit the CA name, certificate profile name, end entity profile name, CN, username, or UPN, or if the value of a variable you used in them changes, Fleet gets new certificates for the hosts that use this CA.
- The client certificate that Fleet uses to authenticate to EJBCA expires. To replace it, edit the CA in **Settings > Integrations > Certificate authorities**, upload the new `.p12` file, and enter its password. Fleet keeps using the current one until EJBCA accepts the new one. Starting 30 days before the earliest expiring client certificate expires, Fleet shows a banner to users with the admin role in Fleet, with a link to **Settings > Integrations > Certificate authorities**. If it expires, Fleet can't get certificates from EJBCA until you upload a new one.
- If EJBCA is temporarily unavailable, Fleet retries the configuration profile up to 3 times before it marks the profile as failed.
- EJBCA changes a semicolon (`;`) in the CN to a slash (`/`). Avoid `;` in the values of the variables you use for the CN.
- Fleet doesn't revoke certificates when you delete a host or a CA. To revoke them, use EJBCA.
- If **Enforce unique DN** is on for your CA in EJBCA, a request fails when another username already has a certificate with the same subject DN. Keep the End entity username consistent for each host.


## Microsoft NDES

The following steps show how to deploy [Microsoft NDES](https://learn.microsoft.com/en-us/windows-server/identity/ad-cs/network-device-enrollment-service-overview) certificates.

### Step 1: Prerequisites for Windows hosts

If you’re deploying NDES certificates to Windows hosts, complete the following prerequisites. If you’re deploying certificates to hosts on other platforms, you can skip this and head to [step 2](#step-2-connect-fleet-to-ndes).

#### Deploy root CA certificate

Windows hosts joined to Active Directory (AD) automatically receive the enterprise root CA certificate through Group Policy (GPO). Hosts that aren’t joined to AD (e.g. cloud-only or BYOD devices) won’t get this certificate automatically, so certificate delivery will fail because the host can’t validate the registration authority (RA) certificate chain.

For non-AD-joined hosts, deploy the root CA certificate using the configuration profile below. Scope it to only non-AD-joined hosts using a label or other targeting method.

Configuration profile:

```xml
<Add>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/RootCATrustedCertificates/Root/<YOURCA>/EncodedCertificate</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">b64</Format>
        </Meta>
        <Data><BASE64_ENCODED_ROOT_CA_CERT></Data>
    </Item>
</Add>
```

Replace `<YOURCA>` in the `LocURI` with a unique identifier for your CA (e.g. `MyOrgRootCA`). See the [RootCATrustedCertificates CSP documentation](https://learn.microsoft.com/en-us/windows/client-management/mdm/rootcacertificates-csp) for more details.

Replace `<BASE64_ENCODED_ROOT_CA_CERT>` with your root CA certificate encoded as a Base64 string by first retrieving the certificate from your NDES server using the SCEP `GetCACert` operation:

```
curl -o ca-certs.p7b "https://<NDES_SERVER>/certsrv/mscep/mscep.dll?operation=GetCACert"
openssl pkcs7 -inform DER -in ca-certs.p7b -print_certs -out certs.pem
```

This returns a bundle with multiple certificates. Then, open `certs.pem` and copy the root CA certificate (the one where subject and issuer are the same). Last, save it to `root-ca.pem` and Base64-encode the DER form:

```
openssl x509 -in root-ca.pem -outform DER -out root-ca.der
base64 -i root-ca.der
```

#### Make the CRL reachable over HTTP

By default, NDES puts LDAP URLs in certificates for the CRL (certificate revocation list) location. Hosts that are joined to AD can reach these LDAP endpoints, but hosts that aren’t joined to AD cannot. When a host can’t reach the CRL location, it can’t validate the certificate and will reject the SCEP response with a certificate validity error.

To fix this, configure NDES to publish the CRL over HTTP so any device can reach it. See Microsoft's [documentation](https://learn.microsoft.com/en-us/windows-server/networking/core-network-guide/cncg/server-certs/configure-the-cdp-and-aia-extensions-on-ca1) for instructions. 

For testing, you can use the [quick CRL workaround](#quick-crl-workaround-for-testing-ndes-on-windows).

#### Make sure the CA server clock is correct

If the CA server’s clock is incorrect, certificates may have `notBefore` timestamps in the future. When this happens, the host rejects the certificate because it appears not valid yet, even though the CA issued it successfully.

There are many reasons a CA server’s clock can drift (e.g. misconfigured time sources, virtualization clock skew, Group Policy conflicts). We recommend working with your infrastructure team to ensure the CA server is using a reliable time synchronization method (e.g. NTP).

For testing, you can force the clock to the current time by running the following on the CA server in PowerShell:

```powershell
Set-Date -Date "2026-03-16 12:00:00"
```

### Step 2: Connect Fleet to NDES

1. In Fleet, head to **Settings > Integrations > Certificate authorities**.

2. Select the **Add CA** button and select **Dynamic SCEP - Okta CA or Microsoft Network Device Enrollment Service (NDES)** in the dropdown.

3. Enter your **SCEP URL**, **Admin URL**, and **Username** and **Password**.

4. Select **Add CA**. Your NDES certificate authority (CA) should appear in the list in Fleet.

The example paths end with `/certsrv/mscep/mscep.dll` and `/certsrv/mscep_admin/` respectively. These path suffixes are the default paths for NDES on Windows Server 2022 and should only be changed if you have customized the paths on your server.

When saving the configuration, Fleet will attempt to connect to the SCEP server to verify the connection, including retrieving a one-time challenge password. This validation also occurs when adding a new SCEP configuration or updating an existing one via API and GitOps, including dry runs. Please ensure the NDES password cache size is large enough to accommodate this validation.

> The default NDES password cache holds only 5 one-time challenge passwords. Each failed enrollment attempt consumes a password. We recommend increasing the cache size on the NDES server for production use.

### Step 3: Add SCEP configuration profile to Fleet

1. Create a [configuration profile](https://fleetdm.com/guides/custom-os-settings) with the SCEP payload. In the profile, for `Challenge`, use `$FLEET_VAR_NDES_SCEP_CHALLENGE`. For `URL`, use `$FLEET_VAR_NDES_SCEP_PROXY_URL`, and make sure to add `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` to `OU`.

2. If you want your certificates to be unique to each host, update the `Subject`. For example, you can use `$FLEET_VAR_HOST_END_USER_IDP_USERNAME`. You can use [Fleet's host variables](https://fleetdm.com/guides/fleet-variables) such as `$FLEET_VAR_HOST_HARDWARE_SERIAL`. For Apple hosts, you can also use any of the [supported variables](https://fleetdm.com/docs/configuration/yaml-files#variables)..

3. For Windows profiles, you also need to set `CAThumbprint` to the SHA1 fingerprint of your **root CA certificate** (not the RA signing certificate). See [How to get the CAThumbprint for Windows SCEP profiles](#how-to-get-the-cathumbprint-for-windows-scep-profiles).

4. In Fleet, head to **Controls > OS settings > Configuration profiles** and add the configuration profile to deploy certificates to your hosts.

When the profile is delivered to your hosts, Fleet will replace the variables. If something fails, errors will appear on each host's **Host details > Controls**.

![NDES SCEP failed profile](../website/assets/images/articles/ndes-scep-failed-profile-405x215@2x.png)

#### Example configuration profiles

<details>
<summary>Apple configuration profile (macOS)</summary>

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>PayloadContent</key>
    <array>
       <dict>
          <key>PayloadContent</key>
          <dict>
             <key>Challenge</key>
             <string>$FLEET_VAR_NDES_SCEP_CHALLENGE</string>
             <key>Key Type</key>
             <string>RSA</string>
             <key>Key Usage</key>
             <integer>5</integer>
             <key>Keysize</key>
             <integer>2048</integer>
             <key>Subject</key>
                    <array>
                        <array>
                          <array>
                            <string>CN</string>
                            <string>%SerialNumber% WIFI</string>
                          </array>
                        </array>
                        <array>
                          <array>
                            <string>OU</string>
                            <string>$FLEET_VAR_CERTIFICATE_RENEWAL_ID</string>
                          </array>
                        </array>
                    </array>
             <key>URL</key>
             <string>$FLEET_VAR_NDES_SCEP_PROXY_URL</string>
          </dict>
          <key>PayloadDisplayName</key>
          <string>WIFI SCEP</string>
          <key>PayloadIdentifier</key>
          <string>com.apple.security.scep.9DCC35A5-72F9-42B7-9A98-7AD9A9CCA3AC</string>
          <key>PayloadType</key>
          <string>com.apple.security.scep</string>
          <key>PayloadUUID</key>
          <string>9DCC35A5-72F9-42B7-9A98-7AD9A9CCA3AC</string>
          <key>PayloadVersion</key>
          <integer>1</integer>
       </dict>
    </array>
    <key>PayloadDisplayName</key>
    <string>SCEP proxy cert</string>
    <key>PayloadIdentifier</key>
    <string>Fleet.WiFi</string>
    <key>PayloadType</key>
    <string>Configuration</string>
    <key>PayloadUUID</key>
    <string>4CD1BD65-1D2C-4E9E-9E18-9BCD400CDEDC</string>
    <key>PayloadVersion</key>
    <integer>1</integer>
</dict>
</plist>
```

</details>
<details>
<summary>Windows configuration profile (device-scope)</summary>

All options in the example profile are required. Replace `<CA_THUMBPRINT>` with your root CA's SHA1 fingerprint. See [How to get the CAThumbprint for Windows SCEP profiles](#how-to-get-the-cathumbprint-for-windows-scep-profiles).

You can add any other options listed under Device/SCEP in the [Microsoft ClientCertificateInstall CSP documentation](https://learn.microsoft.com/en-us/windows/client-management/mdm/clientcertificateinstall-csp).

```xml
<Add>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">node</Format>
        </Meta>
    </Item>
</Add>
<Add>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/ServerURL</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">chr</Format>
        </Meta>
        <Data>$FLEET_VAR_NDES_SCEP_PROXY_URL</Data>
    </Item>
</Add>
<Add>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/Challenge</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">chr</Format>
        </Meta>
        <Data>$FLEET_VAR_NDES_SCEP_CHALLENGE</Data>
    </Item>
</Add>
<Add>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/SubjectName</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">chr</Format>
        </Meta>
        <Data>CN=$FLEET_VAR_HOST_HARDWARE_SERIAL NDES Device Cert,OU=$FLEET_VAR_CERTIFICATE_RENEWAL_ID</Data>
    </Item>
</Add>
<Add>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/KeyUsage</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">int</Format>
        </Meta>
        <Data>160</Data>
    </Item>
</Add>
<Add>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/KeyLength</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">int</Format>
        </Meta>
        <Data>2048</Data>
    </Item>
</Add>
<Add>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/HashAlgorithm</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">chr</Format>
        </Meta>
        <Data>SHA-2</Data>
    </Item>
</Add>
<Add>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/CAThumbprint</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">chr</Format>
        </Meta>
        <Data><CA_THUMBPRINT></Data>
    </Item>
</Add>
<Add>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/EKUMapping</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">chr</Format>
        </Meta>
        <!-- 1.3.6.1.5.5.7.3.2 is the OID for Client Authentication -->
        <Data>1.3.6.1.5.5.7.3.2</Data>
    </Item>
</Add>
<Exec>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/Enroll</LocURI>
        </Target>
    </Item>
</Exec>
```

To create a **user-scope** profile, replace `./Device/` with `./User/` in all `<LocURI>` elements. User-scope profiles require the Windows device to have an Azure AD (Entra ID) user association. Devices with device-only MDM enrollment cannot process user-scope commands.

</details>

## Smallstep

The following steps show how to deploy [Smallstep](https://smallstep.com/) certificates.

> Smallstep is currently supported on macOS, iOS, and iPadOS hosts only. It is not currently supported for Windows hosts. See [fleetdm/fleet#48925](https://github.com/fleetdm/fleet/issues/48925).

### Step 1: Configure Smallstep with Fleet information

Currently, using the Smallstep-Jamf connector is the best practice. Fleet is testing the new Smallstep-Fleet connector.

1. In Smallstep, go to **Settings > Device Management**.

2. Under **Available Providers**, find **Fleet** and click **Connect**.

3. In the Smallstep form, enter your Fleet server URL and a [global observer API token](https://fleetdm.com/guides/fleetctl#create-api-only-user), then click **Connect MDM**.

4. After connecting, note the following details from Smallstep (these values are required in the next step):
  - **SCEP URL**
  - **SCEP Challenge URL**
  - **Challenge Username**
  - **Challenge Password**

### Step 2: Configure Fleet with Smallstep information

1. In Fleet, go to **Settings > Integrations > Certificate authorities** and click **Add CA**. 

2. In the modal, select **Smallstep** from the dropdown and enter a name for your certificate authority (CA). Best practice is all caps snake case (for example, "WIFI_AUTHENTICATION"). This name is used later as a variable name in a configuration profile. Each CA needs a unique name (case-insensitive).

3. For the **Challenge URL**, **Username**, and **Password**, enter the values noted in step 1. For the **SCEP URL**, you'll need to modify the URL provided by Smallstep to use the public proxy route instead. For example, `https://agents.SMALLSTEP_TEAM_NAME.ca.smallstep.com/scep/INTEGRATION_ID` becomes `https://<SMALLSTEP_TEAM_NAME>.scep.smallstep.com/p/agents/<INTEGRATION_ID>`

### Step 3: Add SCEP configuration profile to Fleet

1. Create a [configuration profile](https://fleetdm.com/guides/custom-os-settings) with the SCEP payload. 
  - For `Challenge`, use `$FLEET_VAR_SMALLSTEP_SCEP_CHALLENGE_{CA_NAME}`. 
  - For `URL`, use `$FLEET_VAR_SMALLSTEP_SCEP_PROXY_URL_{CA_NAME}`, and make sure to add `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` to `OU`.

2. Replace the `{CA_NAME}` with the name you created in step 2. For example, if the name of the CA is "WIFI_AUTHENTICATION", the variables will look like this: `$FLEET_VAR_SMALLSTEP_SCEP_CHALLENGE_WIFI_AUTHENTICATION` and `$FLEET_VAR_SMALLSTEP_SCEP_PROXY_URL_WIFI_AUTHENTICATION`.

3. If you want your certificates to be unique to each host, update the `Subject`. For example, you can use `$FLEET_VAR_HOST_END_USER_IDP_USERNAME`. You can also use any of the [supported variables](https://fleetdm.com/guides/fleet-variables).

4. In Fleet, head to **Controls > OS settings > Configuration profiles** and add the configuration profile to deploy certificates to your hosts.

When the profile is delivered to your hosts, Fleet will replace the variables. If something goes wrong, errors will appear on each host's **Host details > Controls**.

#### Example configuration profile

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>PayloadContent</key>
    <array>
       <dict>
          <key>PayloadContent</key>
          <dict>
             <key>Challenge</key>
             <string>$FLEET_VAR_SMALLSTEP_SCEP_CHALLENGE_{CA_NAME}</string>
             <key>Key Type</key>
             <string>RSA</string>
             <key>Key Usage</key>
             <integer>5</integer>
             <key>Keysize</key>
             <integer>2048</integer>
             <key>Subject</key>
                    <array>
                        <array>
                          <array>
                            <string>CN</string>
                            <string>%SerialNumber% WIFI</string>
                          </array>
                        </array>
                        <array>
                          <array>
                            <string>OU</string>
                            <string>$FLEET_VAR_CERTIFICATE_RENEWAL_ID</string>
                          </array>
                        </array>
                    </array>
             <key>URL</key>
             <string>$FLEET_VAR_SMALLSTEP_SCEP_PROXY_URL_{CA_NAME}</string>
          </dict>
          <key>PayloadDisplayName</key>
          <string>WIFI SCEP</string>
          <key>PayloadIdentifier</key>
          <string>com.apple.security.scep.9DCC35A5-72F9-42B7-9A98-7AD9A9CCA3AC</string>
          <key>PayloadType</key>
          <string>com.apple.security.scep</string>
          <key>PayloadUUID</key>
          <string>9DCC35A5-72F9-42B7-9A98-7AD9A9CCA3AC</string>
          <key>PayloadVersion</key>
          <integer>1</integer>
       </dict>
    </array>
    <key>PayloadDisplayName</key>
    <string>SCEP proxy cert</string>
    <key>PayloadIdentifier</key>
    <string>Fleet.WiFi</string>
    <key>PayloadType</key>
    <string>Configuration</string>
    <key>PayloadUUID</key>
    <string>4CD1BD65-1D2C-4E9E-9E18-9BCD400CDEDC</string>
    <key>PayloadVersion</key>
    <integer>1</integer>
</dict>
</plist>
```

## SecureW2

[SecureW2](https://www.securew2.com/) JoinNow PKI can issue certificates to Fleet-managed Apple hosts in two ways:

- **ACME**: SecureW2 generates a configuration profile with an ACME payload and a Wi-Fi payload. Add `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` to the ACME payload's `OU`, set your SSID, and upload the profile to Fleet. By default, the private key is hardware-bound, so only Apple's built-in clients (like Wi-Fi and the built-in VPN client) can use the certificate.
- **SCEP**: Create a **SCEP (Multi-Vendor) Enrollment Token** in SecureW2 and add its SCEP URL and secret to Fleet as a [custom SCEP CA](#any-scep-simple-certificate-enrollment-protocol-ca). SecureW2's dynamic SCEP challenge doesn't work with Fleet's NDES integration.

For the full SecureW2 and Fleet setup, including example profiles, follow the [SecureW2 guide](https://fleetdm.com/guides/deploy-securew2-certificates-with-fleet).

## Hydrant

The following steps show how to deploy [Hydrant](https://www.hidglobal.com/solutions/pki-service) certificates.

The flow for Hydrant differs from the other certificate authorities (CA's). While other CAs in Fleet use a configuration profile to request a certificate, Hydrant uses:
- A script-only software package that makes a request to Fleet's [`POST /request_certificate`](https://fleetdm.com/docs/rest-api/rest-api#request-certificate) API endpoint and installs at enrollment.
- A custom policy that triggers the same script on hosts whose certificate is missing or expiring, so it's automatically renewed.

### Step 1: Create a Hydrant user and obtain its API credentials

1. Log in to your [company's ACM platform](https://help.hydrantid.com/html/authentication.html).

2. Invite a [new user](https://help.hydrantid.com/html/authentication.html) that will be used for certificate generation and ensure it has the [required permissions](https://help.hydrantid.com/html/roles.html) to request certificates.

3. Log out and log back in as the new user.

4. Get the [API keys](https://help.hydrantid.com/html/manageapikeys.html) for the newly created user, make a note of the **Client ID** and **Client Secret**, you will need that to connect Fleet with Hydrant in the next step.

### Step 2: Connect Fleet to Hydrant

1. In Fleet, head to **Settings > Integrations > Certificate authorities**.

2. Select **Add CA** and then choose **Hydrant Enrollment Over Secure Transport (EST)** in the dropdown.

3. Add a **Name** for your certificate authority. The best practice is to create a name based on your use case in all caps snake case (ex. "WIFI_AUTHENTICATION"). Each CA needs a unique name (case-insensitive).

4. Add your Hydrant EST **URL**.

5. Add the Hydrant ID and Key as the **Client ID** and **Client secret** in Fleet respectively.

6. Click **Add CA**. Your Hydrant certificate authority (CA) should appear in the list in Fleet.

### Step 3: Deploy the certificate with a script-only package

A script-only software package installs during setup experience, before the host finishes enrolling. That means the certificate is ready the moment the end user starts using the host.

This custom script will create a certificate signing request (CSR) and make a request to Fleet's ["Request certificate" API endpoint](https://fleetdm.com/docs/rest-api/rest-api#request-certificate).

1. Create an API-only user with the global maintainer role. Learn how to create an API-only user in the [API-only user guide](https://fleetdm.com/guides/fleetctl#create-api-only-user).

2. In Fleet, head to **Controls > Variables** and create a Fleet variable called REQUEST_CERTIFICATE_API_TOKEN. Add the API-only user's API token as the value. You'll use this variable in your script.

3. Make a request to Fleet's [`GET /certificate_authorities` API endpoint](https://fleetdm.com/docs/rest-api/rest-api#list-certificate-authorities-cas) to get the `id` for your Hydrant CA. You'll use this `id` in your script.

4. Download the [`request-hydrant-certificate.sh`](https://github.com/fleetdm/fleet/blob/main/docs/solutions/linux/scripts/request-hydrant-certificate.sh) script template and plug in your own filesystem locations, Fleet server URL and IdP information. For this script to work, the host it's run on has to have openssl, sed, curl and jq installed.

By default, the `certificate` field in the response is a PEM-encoded PKCS7 envelope, not a standard `x509` certificate. The script passes `"return_pem_certificate": true` so Fleet returns a `-----BEGIN CERTIFICATE-----` block that can be written directly to `certificate.pem`.

This script assumes that your company installs a custom Company Portal app or something similar at `/opt/company`, gathers the user's IdP session information, uses username and a password to protect the private key from `/opt/company/userinfo`, and installs the certificate in `/opt/company`. You will want to modify it to match your company's requirements.

For simplicity, the scripts use a `userinfo` file (below). However, the best practice is to load variables from the output of a command or even a separate network request:

```shell
PASSWORD="<Password-for-the-certificate-private-key>"
USERNAME="<End-user-email>"
TOKEN="<End-user-OAuth-IdP-token>"
CLIENT_ID="<OAuth-IdP-client-ID>"
```

Before running this script, add your IdP's introspection URL to `integrations.certificates_idp_introspection_urls` in Fleet's [configuration](https://fleetdm.com/docs/rest-api/rest-api#update-configuration) (Fleet Premium). Fleet only contacts endpoints on that list, and once it has entries, every request to the "Request certificate" endpoint must include `idp_oauth_url`, `idp_token`, and `idp_client_id`. To also restrict the client ID, set `integrations.certificates_idp_client_ids`.

The CSR must include exactly 1 email which matches the IdP username and exactly 1 UPN attribute which is either the IdP username itself or the part before the "@" (for example, if the IdP username is "bob@example.com", the UPN may be "bob" or "bob@example.com"). The comparison is case-insensitive.

5. In Fleet, head to **Software**, select **Add software > Custom package**, and upload your edited script as a `.sh` file (a script with no installer becomes a [script-only package](https://fleetdm.com/guides/deploy-software-packages#script-only-packages)).

6. Head to **Controls > Setup experience > Install software**, select the **Linux** tab, and check the new script-only package so it runs automatically during enrollment.

### Step 4: Renew or restore the certificate automatically

Linux isn't covered by Fleet's [automatic certificate renewal](#renewal). The script-only package in Step 3 only installs once, during setup experience, so it won't fix a certificate that's later deleted or expires. Wire that same package to a policy, so Fleet reinstalls it, and renews the certificate, whenever a host fails the check.

1. In Fleet, head to **Policies** and select **Add policy**. Use the following query to detect whether the certificate is missing or expires in the next 30 days:

```sql
SELECT 1 FROM certificates WHERE path = '/opt/company/certificate.pem' AND not_valid_after > (CAST(strftime('%s', 'now') AS INTEGER) + 2592000);
```

2. Select **Save**, target only **Linux**, then select **Save** again.

3. On the **Policies** page, select the pencil icon in your new policy's **Automation** column.

4. In the **Automation** dropdown, choose **Install software**, select the script-only package you uploaded in Step 3, and select **Save**.

5. Now, any host missing `/opt/company/certificate.pem`, or whose certificate expires within 30 days, fails the policy, and Fleet reinstalls the package to renew it.

## Google CAS

The following steps show how to deploy certificates from Google Cloud's [Certificate Authority Service (CAS)](https://cloud.google.com/certificate-authority-service).

Google CAS doesn't support the SCEP or EST enrollment protocols, so it doesn't use a configuration profile. While other CAs in Fleet use a configuration profile to request a certificate, Google CAS uses:
- A script-only software package that makes a request to Fleet's [`POST /request_certificate`](https://fleetdm.com/docs/rest-api/rest-api#request-certificate) API endpoint and installs at enrollment.
- A custom policy that triggers the same script on hosts whose certificate is missing or expiring, so it's automatically renewed.

### Step 1: Create the CA pool and service account in Google Cloud

1. In the Google Cloud console, enable the [Certificate Authority Service](https://cloud.google.com/certificate-authority-service) API and create a CA pool with an issuing CA.

2. Create a service account and grant it the **CA Service Certificate Manager** role.

3. Create a JSON key for the service account and store it in a secure location (e.g., 1Password). You'll need it to connect Fleet in the next step.

### Step 2: Connect Fleet to Google CAS

1. In Fleet, head to **Settings > Integrations > Certificate authorities**.

2. Select **Add CA** and then choose **Google Certificate Authority Service (CAS)** in the dropdown.

3. Add a **Name** for your certificate authority. The best practice is to create a name based on your use case in all caps snake case (ex. "WIFI_AUTHENTICATION"). Each CA needs a unique name (case-insensitive).

4. Add your Google Cloud **Project ID**, **Location**, and **CA pool**.

5. Add the service account JSON key as the **Service account key**.

6. Click **Add CA**. Your Google CAS certificate authority (CA) should appear in the list in Fleet.

### Step 3: Deploy the certificate with a script-only package

A script-only software package installs during setup experience, before the host finishes enrolling. That means the certificate is ready the moment the end user starts using the host.

This custom script will create a certificate signing request (CSR) and make a request to Fleet's ["Request certificate" API endpoint](https://fleetdm.com/docs/rest-api/rest-api#request-certificate).

1. Create an API-only user with the global maintainer role. Learn how to create an API-only user in the [API-only user guide](https://fleetdm.com/guides/fleetctl#create-api-only-user).

2. In Fleet, head to **Controls > Variables** and create a Fleet variable called REQUEST_CERTIFICATE_API_TOKEN. Add the API-only user's API token as the value. You'll use this variable in your script.

3. Make a request to Fleet's [`GET /certificate_authorities` API endpoint](https://fleetdm.com/docs/rest-api/rest-api#list-certificate-authorities-cas) to get the `id` for your Google CAS CA. You'll use this `id` in your script.

4. Download the [`request-google-certificate.sh`](https://github.com/fleetdm/fleet/blob/main/docs/solutions/linux/scripts/request-google-certificate.sh) script template and plug in your own filesystem locations, Fleet server URL and IdP information. For this script to work, the host it's run on has to have openssl, sed, curl and jq installed.

By default, the `certificate` field in the response is a PEM-encoded PKCS7 envelope, not a standard `x509` certificate. The script passes `"return_pem_certificate": true` so Fleet returns a `-----BEGIN CERTIFICATE-----` block that can be written directly to `certificate.pem`.

This script assumes that your company installs a custom Company Portal app or something similar at `/opt/company`, gathers the user's IdP session information, uses username and a password to protect the private key from `/opt/company/userinfo`, and installs the certificate in `/opt/company`. You will want to modify it to match your company's requirements.

For simplicity, the scripts use a `userinfo` file (below). However, the best practice is to load variables from the output of a command or even a separate network request:

```shell
PASSWORD="<Password-for-the-certificate-private-key>"
USERNAME="<End-user-email>"
TOKEN="<End-user-OAuth-IdP-token>"
CLIENT_ID="<OAuth-IdP-client-ID>"
```

Before running this script, add your IdP's introspection URL to `integrations.certificates_idp_introspection_urls` in Fleet's [configuration](https://fleetdm.com/docs/rest-api/rest-api#update-configuration) (Fleet Premium). Fleet only contacts endpoints on that list, and once it has entries, every request to the "Request certificate" endpoint must include `idp_oauth_url`, `idp_token`, and `idp_client_id`. To also restrict the client ID, set `integrations.certificates_idp_client_ids`.

The CSR must include exactly 1 UPN attribute (otherName:msUPN) set to the end user's IdP username, and no other named SANs (email, DNS, URI, IP). Google CAS rejects CSRs that mix named SANs with the UPN. The comparison is case-insensitive.

5. In Fleet, head to **Software**, select **Add software > Custom package**, and upload your edited script as a `.sh` file (a script with no installer becomes a script-only package).

6. Head to **Controls > Setup experience > Install software**, select the Linux tab, and check the new script-only package so it runs automatically during enrollment.

### Step 4: Renew or restore the certificate automatically

Linux isn't covered by Fleet's automatic certificate renewal. The script-only package in Step 3 only installs once, during setup experience, so it won't fix a certificate that's later deleted or expires. Wire that same package to a policy, so Fleet reinstalls it, and renews the certificate, whenever a host fails the check.

1. In Fleet, head to **Policies** and select **Add policy**. Use the following query to detect whether the certificate is missing or expires in the next 30 days:
```sql
SELECT 1 FROM certificates WHERE path = '/opt/company/certificate.pem' AND not_valid_after > (CAST(strftime('%s', 'now') AS INTEGER) + 2592000);
```

2. Select **Save**, target only **Linux**, then select **Save** again.

3. On the **Policies** page, select the pencil icon in your new policy's **Automation** column.

4. In the **Automation** dropdown, choose **Install software**, select the script-only package you uploaded in Step 3, and select **Save**.

5. Now, any host missing `/opt/company/certificate.pem`, or whose certificate expires within 30 days, fails the policy, and Fleet reinstalls the package to renew it.

## Any SCEP (Simple Certificate Enrollment Protocol) CA

The following steps show how to deploy certificates from any certificate authority that supports the [SCEP protocol](https://en.wikipedia.org/wiki/Simple_Certificate_Enrollment_Protocol) certificate authority (CA).

### Step 1: Connect Fleet to a SCEP CA

1. In Fleet, head to **Settings > Integrations > Certificate authorities**.

2. Select the **Add CA** button and select **Custom Simple Certificate Enrollment Protocol (SCEP)** in the dropdown.

3. Add a **Name** for your certificate authority. The best practice is to create a name based on your use case in all caps snake case (for example, "WIFI_AUTHENTICATION"). This name will be used later as a variable name in a configuration profile. Each CA needs a unique name (case-insensitive).

4. Add your **SCEP URL** and **Challenge**.

5. Select **Add CA**. Your SCEP certificate authority (CA) should appear in the list in Fleet.

> Windows can't request a CA by name. Windows hosts get their certificates from the CA your SCEP server uses when no CA name is sent. If your SCEP server hosts multiple CAs, use a SCEP URL that points to the CA you want for Windows hosts.

### Step 2: Add SCEP configuration profile to Fleet

To deploy SCEP certificates to macOS, iOS, iPadOS, and Windows hosts, we'll follow the steps below to add a configuration profile to Fleet. 

For Android hosts, we use a configuration profile and a certificate template. Follow the [Android steps](#android-deploy-certificate) instead.

1. Create a [configuration profile](https://fleetdm.com/guides/custom-os-settings) with the SCEP payload. In the profile, for `Challenge`, use `$FLEET_VAR_CUSTOM_SCEP_CHALLENGE_{CA_NAME}`. For `URL`, use `$FLEET_VAR_CUSTOM_SCEP_PROXY_URL_{CA_NAME}`, and make sure to add `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` to `OU`.

2. Replace the `{CA_NAME}` with the name you created in step 1. For example, if the name of the CA is "WIFI_AUTHENTICATION", the variables will look like this: `$FLEET_VAR_CUSTOM_SCEP_CHALLENGE_WIFI_AUTHENTICATION` and `$FLEET_VAR_CUSTOM_SCEP_PROXY_URL_WIFI_AUTHENTICATION`.

3. If you want your certificates to be unique to each host, update the `Subject`. For example, you can use `$FLEET_VAR_HOST_END_USER_IDP_USERNAME`. You can also use any of the [supported variables](https://fleetdm.com/guides/fleet-variables).

4. In Fleet, head to **Controls > OS settings > Configuration profiles** and add the configuration profile to deploy certificates to your hosts.

When the profile is delivered to your hosts, Fleet will replace the variables. If something goes wrong, errors will appear on each host's **Host details > Controls**.

#### Example configuration profiles

<details>
<summary>Apple configuration profile</summary>

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>PayloadContent</key>
    <array>
       <dict>
          <key>PayloadContent</key>
          <dict>
             <key>Challenge</key>
             <string>$FLEET_VAR_CUSTOM_SCEP_CHALLENGE_{CA_NAME}</string>
             <key>Key Type</key>
             <string>RSA</string>
             <key>Key Usage</key>
             <integer>5</integer>
             <key>Keysize</key>
             <integer>2048</integer>
             <key>Subject</key>
                    <array>
                        <array>
                          <array>
                            <string>CN</string>
                            <string>%SerialNumber% WIFI</string>
                          </array>
                        </array>
                        <array>
                          <array>
                            <string>OU</string>
                            <string>$FLEET_VAR_CERTIFICATE_RENEWAL_ID</string>
                          </array>
                        </array>
                    </array>
             <key>URL</key>
             <string>$FLEET_VAR_CUSTOM_SCEP_PROXY_URL_{CA_NAME}</string>
          </dict>
          <key>PayloadDisplayName</key>
          <string>WIFI SCEP</string>
          <key>PayloadIdentifier</key>
          <string>com.apple.security.scep.9DCC35A5-72F9-42B7-9A98-7AD9A9CCA3AC</string>
          <key>PayloadType</key>
          <string>com.apple.security.scep</string>
          <key>PayloadUUID</key>
          <string>9DCC35A5-72F9-42B7-9A98-7AD9A9CCA3AC</string>
          <key>PayloadVersion</key>
          <integer>1</integer>
       </dict>
    </array>
    <key>PayloadDisplayName</key>
    <string>SCEP proxy cert</string>
    <key>PayloadIdentifier</key>
    <string>Fleet.WiFi</string>
    <key>PayloadType</key>
    <string>Configuration</string>
    <key>PayloadUUID</key>
    <string>4CD1BD65-1D2C-4E9E-9E18-9BCD400CDEDC</string>
    <key>PayloadVersion</key>
    <integer>1</integer>
</dict>
</plist>
```

</details>
<details>
<summary>Windows configuration profile</summary>

All options in the example profile are required. To get the CAThumbprint of your SCEP server follow [these steps](#how-to-get-the-cathumbprint-for-windows-scep-profiles).

You can add any other options listed under Device/SCEP in the [Microsoft documentation](https://learn.microsoft.com/en-us/windows/client-management/mdm/clientcertificateinstall-csp).

```xml
<Replace>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">node</Format>
        </Meta>
    </Item>
</Replace>
<Replace>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/KeyUsage</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">int</Format>
        </Meta>
        <Data>160</Data>
    </Item>
</Replace>
<Replace>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/KeyLength</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">int</Format>
        </Meta>
        <Data>1024</Data>
    </Item>
</Replace>
<Replace>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/HashAlgorithm</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">chr</Format>
        </Meta>
        <Data>SHA-1</Data>
    </Item>
</Replace>
<Replace>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/SubjectName</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">chr</Format>
        </Meta>
        <Data>CN=$FLEET_VAR_HOST_HARDWARE_SERIAL WIFI,OU=$FLEET_VAR_CERTIFICATE_RENEWAL_ID</Data>
    </Item>
</Replace>
<Replace>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/EKUMapping</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">chr</Format>
        </Meta>
        <Data>1.3.6.1.5.5.7.3.2</Data>
    </Item>
</Replace>
<Replace>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/ServerURL</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">chr</Format>
        </Meta>
        <Data>$FLEET_VAR_CUSTOM_SCEP_PROXY_URL_{CA_NAME}</Data>
    </Item>
</Replace>
<Replace>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/Challenge</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">chr</Format>
        </Meta>
        <Data>$FLEET_VAR_CUSTOM_SCEP_CHALLENGE_{CA_NAME}</Data>
    </Item>
</Replace>
<Replace>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/CAThumbprint</LocURI>
        </Target>
        <Meta>
            <Format xmlns="syncml:metinf">chr</Format>
        </Meta>
        <Data><CA_THUMBPRINT></Data>
    </Item>
</Replace>
<Exec>
    <Item>
        <Target>
            <LocURI>./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/Enroll</LocURI>
        </Target>
    </Item>
</Exec>
```

</details>

1. Create a configuration profile (see examples above) with the SCEP payload. In the profile, for `Challenge`, use `$FLEET_VAR_CUSTOM_SCEP_CHALLENGE_{CA_NAME}`. For `URL`, use `$FLEET_VAR_CUSTOM_SCEP_PROXY_URL_{CA_NAME}`, and make sure to add `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` to `OU`.

2. Replace the `{CA_NAME}` with the name you created in step 3. For example, if the name of the CA is "WIFI_AUTHENTICATION", the variables will look like this: `$FLEET_VAR_CUSTOM_SCEP_CHALLENGE_WIFI_AUTHENTICATION` and `$FLEET_VAR_CUSTOM_SCEP_PROXY_URL_WIFI_AUTHENTICATION`.

3. If you want your certificates to be unique to each host, update the `Subject`. For example, you can use `$FLEET_VAR_HOST_END_USER_IDP_USERNAME`. You can also use any of the [supported variables](https://fleetdm.com/guides/fleet-variables).

4. In Fleet, head to **Controls > OS settings > Configuration profiles** and add the configuration profile to deploy certificates to your hosts.

When the profile is delivered to your hosts, Fleet will replace the variables. If something goes wrong, errors will appear on each host's **Host details > Controls**.

### Android: Deploy certificate

How to deploy SCEP certificates to Android hosts:

1. Create a `add-certificates-to-work-profile.json` file, copy/paste the below JSON into it, and then, in Fleet, head to **Controls > OS settings > Configuration profiles**, select **Add profile** (then **Create manually**, if the AI profile builder opens), and upload your new `add-certificates-to-work-profile.json` profile.

```json
{
  "privateKeySelectionEnabled": true
}
```

2. In Fleet, head to **Controls > OS settings > Certificates** and select **Add certificate**.

3. In **Name**, enter a name for the certificate (e.g., "wifi-certificate"). This name is used as the certificate alias to reference in configuration profiles (e.g. [WiFi configuration](https://developers.google.com/android/management/configure-networks#eap_authentication)).

4. In **Certificate authority**, select the custom SCEP CA you created in step 1.

5. In **Subject name (SN)**, enter the certificate's subject name (SN). Separate subject fields with a comma (`,`). 

6. In **SubjSubject alternative name (SAN)**, enter the certificate's SAN. Separate SAN fields with a comma (`,`). Each field is a key-value pair. See [supported keys](https://fleetdm.com/docs/configuration/yaml-files#android-settings-certificates).

7. Select **Save**. Fleet will deploy the certificate to your Android hosts.

You can use [Fleet's host variables](https://fleetdm.com/guides/fleet-variables) in **Subject name** and **Subject alternative name** to make the certificate unique to each host.

If something goes wrong, errors will appear on each host's **Host details > Controls**.

How does this work? Fleet installs the "Fleet" Android app on each host. Every 15 minutes, the app checks for new certificates, retrieves any from the custom SCEP CA, and installs them in the [Android Keystore](https://developer.android.com/privacy-and-security/keystore).

When the host is on Wi-Fi with enough battery, certificates install right after the "Fleet" Android app is installed. When the battery is low or the host is in power saving mode, Android delays the app's check. If an end user can't connect to Wi-Fi or VPN because their certificate hasn't arrived, ask them to open the Fleet app. Opening the app tells Android to run the delayed check.

> For additional data on the device itself, open the Fleet Android app, and select **App version** 8 times. The first time a toast will appear saying, "Fleet Agent version copied", but after the eighth time it's selected, a debug information screen will appear. Here you can see information about the certificates and their states, the last error, and logs. To view logs, select the menu icon near the copy icon in the upper right. On the Logs screen, select "Info" in the upper right to change the log level that's displayed.

## Any EST (Enrollment over Secure Transport) CA

The following steps show how to deploy certificates from any certificate authority (CA) that supports the [EST protocol](https://en.wikipedia.org/wiki/Enrollment_over_Secure_Transport).

The flow for EST is similar to Hydrant, and differs from the other certificate authorities. While other CAs in Fleet use a configuration profile to request a certificate, EST uses:
- A script-only software package that makes a request to Fleet's [`POST /request_certificate`](https://fleetdm.com/docs/rest-api/rest-api#request-certificate) API endpoint and installs at enrollment.
- A custom policy that triggers the same script on hosts whose certificate is missing or expiring, so it's automatically renewed.

### Step 1: Obtain API credentials

This step will vary between providers. EST servers require a `username` and `password` for authentication. These may be obtained from your company's certificate authority administrator.

### Step 2: Connect Fleet to the EST server

1. In Fleet, head to **Settings > Integrations > Certificate authorities**.

2. Select **Add CA** and then choose **Custom Enrollment over Secure Transport (EST)** in the dropdown.

3. Add a **Name** for your certificate authority. The best practice is to create a name based on your use case in all caps snake case (ex. "WIFI_AUTHENTICATION"). Each CA needs a unique name (case-insensitive).

4. Add your EST **URL**.

5. Add the username and password as the **Username** and **Password** in Fleet respectively.

6. Click **Add CA**. Your EST certificate authority (CA) should appear in the list in Fleet.

### Step 3: Deploy the certificate with a script-only package

A script-only software package installs during setup experience, before the host finishes enrolling. That means the certificate is ready the moment the end user starts using the host.

The script will create a certificate signing request (CSR) and make a request to Fleet's ["Request certificate" API endpoint](https://fleetdm.com/docs/rest-api/rest-api#request-certificate).

1. Create an API-only user with the global maintainer role. Learn how to create an API-only user in the [API-only user guide](https://fleetdm.com/guides/fleetctl#create-api-only-user).

2. In Fleet, head to **Controls > Variables** and create a Fleet variable called REQUEST_CERTIFICATE_API_TOKEN. Add the API-only user's API token as the value. You'll use this variable in your script. Optionally, you can use HTTP signatures instead of an API token. [Learn more](#http-signatures).

3. Make a request to Fleet's [`GET /certificate_authorities` API endpoint](https://fleetdm.com/docs/rest-api/rest-api#list-certificate-authorities-cas) to get the `id` for your EST CA. You'll use this `id` in your script.

4. Download the [`request-est-certificate.sh`](https://github.com/fleetdm/fleet/blob/main/docs/solutions/linux/scripts/request-est-certificate.sh) script template and plug in your own filesystem locations, Fleet server URL and IdP information. For this script to work, the host it's run on has to have openssl, sed, curl and jq installed.

By default, the `certificate` field in the response is a PEM-encoded PKCS7 envelope, not a standard `x509` certificate. The script passes `"return_pem_certificate": true` so Fleet returns a `-----BEGIN CERTIFICATE-----` block that can be written directly to `certificate.pem`.

This script assumes that your company installs a custom Company Portal app or something similar at `/opt/company`, gathers the user's IdP session information, uses username and a password to protect the private key from `/opt/company/userinfo`, and installs the certificate in `/opt/company`. You will want to modify it to match your company's requirements.

For simplicity, the scripts use a `userinfo` file (below). However, the best practice is to load variables from the output of a command or even a separate network request:

```shell
PASSWORD="<Password-for-the-certificate-private-key>"
USERNAME="<End-user-email>"
TOKEN="<End-user-OAuth-IdP-token>"
CLIENT_ID="<OAuth-IdP-client-ID>"
```

Before running this script, add your IdP's introspection URL to `integrations.certificates_idp_introspection_urls` in Fleet's [configuration](https://fleetdm.com/docs/rest-api/rest-api#update-configuration) (Fleet Premium). Fleet only contacts endpoints on that list, and once it has entries, every request to the "Request certificate" endpoint must include `idp_oauth_url`, `idp_token`, and `idp_client_id`. To also restrict the client ID, set `integrations.certificates_idp_client_ids`.

The CSR must include exactly 1 email which matches the IdP username and exactly 1 UPN attribute which is either the IdP username itself or the part before the "@" (for example, if the IdP username is "bob@example.com", the UPN may be "bob" or "bob@example.com"). The comparison is case-insensitive.

5. In Fleet, head to **Software**, select **Add software > Custom package**, and upload your edited script as a `.sh` file (a script with no installer becomes a [script-only package](https://fleetdm.com/guides/deploy-software-packages#script-only-packages)).

6. Head to **Controls > Setup experience > Install software**, select the **Linux** tab, and check the new script-only package so it runs automatically during enrollment.

### Step 4: Renew or restore the certificate automatically

Linux isn't covered by Fleet's [automatic certificate renewal](#renewal). The script-only package in Step 3 only installs once, during setup experience, so it won't fix a certificate that's later deleted or expires. Wire that same package to a policy, so Fleet reinstalls it, and renews the certificate, whenever a host fails the check.

1. In Fleet, head to **Policies** and select **Add policy**. Use the following query to detect whether the certificate is missing or expires in the next 30 days:

```sql
SELECT 1 FROM certificates WHERE path = '/opt/company/certificate.pem' AND not_valid_after > (CAST(strftime('%s', 'now') AS INTEGER) + 2592000);
```

2. Select **Save**, target only **Linux**, then select **Save** again.

3. On the **Policies** page, select the pencil icon in your new policy's **Automation** column.

4. In the **Automation** dropdown, choose **Install software**, select the script-only package you uploaded in Step 3, and select **Save**.

5. Now, any host missing `/opt/company/certificate.pem`, or whose certificate expires within 30 days, fails the policy, and Fleet reinstalls the package to renew it.

## Renewal

Fleet will automatically renew certificates on Apple (macOS, iOS, iPadOS), Windows, and Android hosts 30 days before expiration. If the entire validity period is less than or equal to 30 days (e.g. 20 days), Fleet will automatically renew at half the validity period (e.g. 10 days). Currently, Fleet does not support automatic renewal for Linux hosts.

Automatic renewal is only supported if the validity period is set to 2 days or longer.

If an end user is on vacation (offline for more than 30 days), their certificate might expire, and they'll lose access to Wi-Fi or VPN. To reconnect them, ask your end users to temporarily connect to a different network so that Fleet can deliver a new certificate.

Fleet automatically retries each failed macOS, iOS, iPadOS, Windows, and Android certificate up to 3 times per host, checking every 30 seconds for certificates to resend. Learn more in the [4.38.0 release article](https://fleetdm.com/releases/fleet-4-38-0#failed-profile-redelivery). Note that manually resending a profile does not reset the automatic retry counter.

> Currently, for NDES, Smallstep, ACME, and SCEP CAs, Fleet requires that the ⁠`$FLEET_VAR_CERTIFICATE_RENEWAL_ID` variable is in the certificate's OU (Organizational Unit) for automatic renewal to work for Apple and Windows hosts. In some use cases, it can go in the CN (Common Name) instead. For some CAs, including [NDES](https://learn.microsoft.com/en-us/windows-server/identity/ad-ds/plan/active-directory-domain-services-maximum-limits?utm_source=chatgpt.com#:~:text=OU%20names%20can%20only%20be%2064%20characters%20long.), the OU has a maximum length of 64 characters so any characters beyond this limit get truncated, causing the renewal to fail.
>
> The `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` is a 36 character UUID. Please make sure that any additional variables or content combined with it do not exceed the remaining 28 characters.
>
> Please confirm your CA keeps the OU value in the certificate it issues. If it doesn't (for example, Okta), put the variable in the CN instead. Fleet only reads the first 255 characters of the CN, so keep the text before the variable short.
>
> 
> For SCEP and ACME credential assets with data hosted by Fleet, put `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` in the `OU` of the asset data's `Subject`. Fleet renews these certificates on the same schedule as configuration profiles.
> 
> On Windows, put the certificate (SCEP) settings in their own profile. Fleet resends the whole profile when it renews a certificate, so other settings in the same profile, like Wi-Fi or VPN, are resent too and can cause the renewal to fail.
>
> Fleet ignores vendor-specific renewal keys in a profile (e.g. `RedeployProfileBeforeCertificateExpiresInDays`) and always uses the renewal timing described above.
>
> If automatic renewal fails, you can resend the configuration profile manually on the host's **Host details** page, the end user's **Fleet Desktop > My Device** page, or via [Fleet's API](https://fleetdm.com/docs/rest-api/rest-api#resend-configuration-profile).
>
> `$FLEET_VAR_SCEP_RENEWAL_ID` is deprecated as of Fleet 4.86.0. It's maintained for backwards compatibility. Please use `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` instead.

## Advanced

### Managing CA configurations with GitOps

NOTE: the following instructions are based on the example of configuring the [Okta CA for deploying SCEP certificates](#okta). All CA integration options can be managed with GitOps. Below are the top-level keys for each integration type. (The attributes / values for each integration type will vary):

```
  certificate_authorities:
    custom_est_proxy:
    custom_scep_proxy:
    digicert:
    ejbca:
    hydrant:
    google_cas:
    ndes_scep_proxy:
    smallstep:
```

1. To configure for GitOps, in `git` or your repository management solution (e.g., GitHub), add a new repository secret. This will allow you to securely add the password or any other secret required for the integration into your YAML configuration as a variable string. 

In GitHub, open your Fleet GitOps repository, go to **Settings > Secrets and variables > Actions**, then click the "New repository secret" button.

2. Populate the "Name" field with your variable name (e.g., `FLEET_OKTA_CA_NDES_PASSWORD` - make sure to **NOT** include the $ character) and populate the "Secret" field with the Okta CA password created in Step 1 of the Okta CA setup above.

3. Add something like the following to the `default.yml` file in your Fleet GitOps repo under `org_settings` (For each integration type key / values will vary):

```
org_settings:
  certificate_authorities:
    ndes_scep_proxy:
      url: https://your-okta-org.okta.com/scep
      admin_url: https://your-okta-org.okta.com/scep/challenge
      username: your-username
      password: "$FLEET_OKTA_CA_NDES_PASSWORD"
```

4. Add a reference like the following (e.g., `FLEET_OKTA_CA_NDES_PASSWORD`) for the new repository secret in the `workflow.yml` file:

```
        # In addition, specify or add secrets for all the environment variables that are mentioned in the global/team YAML files.
        env:
          FLEET_API_TOKEN: ${{ secrets.FLEET_API_TOKEN }}
          FLEET_GLOBAL_ENROLL_SECRET: ${{ secrets.FLEET_GLOBAL_ENROLL_SECRET }}
          FLEET_OKTA_CA_NDES_PASSWORD: ${{ secrets.FLEET_OKTA_CA_NDES_PASSWORD }}
          FLEET_URL: ${{ secrets.FLEET_URL }}
          FLEET_WORKSTATIONS_CANARY_ENROLL_SECRET: ${{ secrets.FLEET_WORKSTATIONS_CANARY_ENROLL_SECRET }}
          FLEET_WORKSTATIONS_ENROLL_SECRET: ${{ secrets.FLEET_WORKSTATIONS_ENROLL_SECRET }}
```

5. Merge the committed changes via your standard commit workflow.

### User-scoped certificates

You can deploy a user-scoped certificate on macOS and Windows hosts using a user-scoped configuration profile.

1. Follow the instructions above to connect Fleet to your certificate authority (CA).

2. Create a certificate [configuration profile](#example-configuration-profiles). For Windows, replace `./Device` with `./User` in all `<LocURI>` elements. For macOS, set `PayloadScope` to `User`.

3. In Fleet, navigate to **Controls > OS settings > Configuration profiles** and upload the configuration profile you created.

For macOS hosts, user-scoped certificates only work if the `login` keychain is unlocked. If it's locked, MDM commands to install the certificate configuration profile will always return `NotNow`. To check whether the `login` keychain is unlocked, open Keychain Access on the Mac. An unlocked icon should appear to the left of the `login` keychain under **Default keychains**. If it's locked, right-click on the `login` keychain to unlock it.

For Windows hosts, user-scoped profiles require the device to have an Azure AD (Entra ID) user association. Devices with device-only MDM enrollment do not have a user context and will reject all `./User/` CSP commands. Azure AD-joined devices with user enrollment support user-scope profiles.

### Deliver certificates with declarations (DDM)

Some declarations, like passkey attestation (`com.apple.configuration.security.passkey.attestation`), must reference a certificate delivered as an asset. To deliver one from your NDES, Smallstep, or custom SCEP certificate authority (CA), upload a SCEP credential asset and have Fleet host its data. This is supported on macOS 14+, iOS 17+, and iPadOS 17+.

1. Follow the instructions above to connect Fleet to your CA.

2. Create the asset data (`.json`). For `URL` and `Challenge`, use your CA's variables. Add `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` to the `OU` so Fleet can [renew](#renewal) the certificate.

3. Create a SCEP credential asset (`com.apple.asset.credential.scep`) and set `Reference.DataURL` to `$FLEET_VAR_ASSET_DATA_URL`.

4. Create a declaration that references the asset's `Identifier`.

5. In Fleet, head to **Controls > OS settings > Configuration profiles**. Select **Advanced** to add the asset and its data, then add the declaration.

#### Example asset data

```json
{
  "URL": "$FLEET_VAR_CUSTOM_SCEP_PROXY_URL_WIFI_AUTHENTICATION",
  "Challenge": "$FLEET_VAR_CUSTOM_SCEP_CHALLENGE_WIFI_AUTHENTICATION",
  "Subject": [
    [["CN", "$FLEET_VAR_HOST_HARDWARE_SERIAL"]],
    [["OU", "$FLEET_VAR_CERTIFICATE_RENEWAL_ID"]]
  ],
  "Keysize": 2048,
  "Key Type": "RSA",
  "Key Usage": 5
}
```

#### Example asset

```json
{
  "Type": "com.apple.asset.credential.scep",
  "Identifier": "com.example.scep-certificate",
  "Payload": {
    "Reference": {
      "DataURL": "$FLEET_VAR_ASSET_DATA_URL",
      "ContentType": "application/json"
    }
  }
}
```

#### Example declaration

```json
{
  "Type": "com.apple.configuration.security.certificate",
  "Identifier": "com.example.scep-certificate-config",
  "Payload": {
    "CredentialAssetReference": "com.example.scep-certificate"
  }
}
```

On macOS, passkey attestation is only supported on supervised hosts and must be user-scoped. Set `PayloadScope` to `User` in the declaration, and Fleet delivers the asset to the user channel.

To deliver an ACME certificate, upload an ACME credential asset (`com.apple.asset.credential.acme`) the same way. ACME asset data supports `$FLEET_VAR_HOST_*` variables (for example, `ClientIdentifier` set to `$FLEET_VAR_HOST_HARDWARE_SERIAL`), but not CA variables. Add `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` to the `OU` in `Subject` for automatic renewal.

### Editing certificate configuration profiles on Apple (macOS, iOS, iPadOS) hosts

When you edit a certificate configuration profile for Apple hosts, via GitOps, a new certificate will be added to each hosts' Keychain and the old certificate will be removed. It takes a couple minutes for the old certificate to be removed.

### HTTP signatures

If you're deploying certificates from an [EST](#any-est-enrollment-over-secure-transport-ca) certificate authority, you can use HTTP signatures instead of a Fleet API token to authenticate requests to Fleet's ["Request certificate" endpoint](https://fleetdm.com/docs/rest-api/rest-api#request-certificate).

This is only supported on Linux hosts with TPM (Trusted Platform Module) hardware that enroll to Fleet using a Fleet agent generated (`fleetctl package`) with the `--fleet-managed-host-identity-certificate` flag.

A host can only request a certificate for its own end user. Fleet rejects HTTP signature requests whose CSR email and UPN don't match the end user recorded for the host, and rejects requests from hosts that have no recorded end user. The end user comes from SCIM or from end user authentication during enrollment, so make sure `$USERNAME` in the script below is that same identity. To turn this check off, set `integrations.certificates_disable_host_end_user_binding` to `true` in Fleet's [configuration](https://fleetdm.com/docs/rest-api/rest-api#update-configuration).

This method also requires a means of signing the HTTP request using the TPM key. Fleet has provided a reference implementation written in Go in the Fleet repository under [/orbit/cmd/fetch_cert/](https://github.com/fleetdm/fleet/blob/main/orbit/cmd/fetch_cert/main.go). 

The [`request-est-certificate-http-signatures.sh`](https://github.com/fleetdm/fleet/blob/main/docs/solutions/linux/scripts/request-est-certificate-http-signatures.sh) script template assumes the reference implementation has been distributed to the machine requesting the certificate.

### Assumptions and limitations

* NDES SCEP proxy is currently supported for macOS, iOS, iPadOS, and Windows devices.
* Fleet server assumes a one-time challenge password expiration time of 60 minutes.
* On **Windows**, SCEP challenge strings should NOT include `base64` encoding or special characters such as `! @ # $ % ^ & * _`, and Common Names (CN) should NOT include `+` characters.
* The Windows SCEP client adds ⁠/pkiclient.exe to the SCEP server URL. When using Fleet's SCEP proxy to deploy certificates, Fleet removes it, allowing you to use non-NDES SCEP servers.
* On **Windows** hosts, Fleet supports one proxied certificate per configuration profile. To deploy multiple certificates to a host, use a separate configuration profile for each certificate.
* On **Windows** hosts, Fleet verifies proxied SCEP certificates (Custom SCEP proxy and NDES) by observing the issued certificate on the host via osquery. If the certificate never appears, or if the upstream CA returns an error, Fleet resends the profile and tries again, up to 3 times, before marking it **Failed**. This requires osquery 5.23.1 or later on the host. See [Verifying Windows SCEP certificates](#verifying-windows-scep-certificates).
* On **Windows** hosts, Fleet will not remove deployed certificates when configuration profiles are removed from Fleet or when host is transferred to another fleet.

### Troubleshooting NDES on Windows

If SCEP enrollment fails on a Windows device, the error `0x800B0101` ("A required certificate is not within its validity period") can indicate any of three issues:

1. **Root CA not trusted**: The device doesn't trust the CA that issued the NDES RA certificates. Fix: deploy the root CA certificate to the device's Trusted Root Certification Authorities store via an MDM profile.

2. **CRL not reachable**: The device can't fetch the Certificate Revocation List because the CA only publishes CRLs via LDAP. Fix: configure the CA to publish CRLs via an HTTP endpoint. See [Step 1: Prerequisites for Windows hosts](#step-1-prerequisites-for-windows-hosts).

3. **CA clock skew**: The CA server's clock is ahead of the device, causing certificates to have `notBefore` timestamps in the future. Fix: synchronize the CA server's clock via NTP.

If NDES returns `pkiStatus=FAILURE, failInfo=badRequest`, the NDES password cache may be full. Increase the cache size on the NDES server (see [Step 1: Prerequisites for Windows hosts](#step-1-prerequisites-for-windows-hosts)).

Fleet treats challenge-fetch errors differently depending on whether waiting is likely to help:

- **Temporary errors** from the NDES admin URL, such as a timeout or a 5xx while NDES is restarting, leave the profile **Pending**. Fleet tries again on its next attempt and does not use up one of the profile's [retries](#retries).
- **Errors that need an admin to act** fail the profile right away, with the same message as before: invalid NDES admin credentials, an account without permission to enroll on behalf of others, and a full password cache. A full cache fails immediately on purpose, because retrying into a full cache only adds to the pressure that filled it.

### How the SCEP proxy works

Fleet acts as a middleman between the host and the NDES or SCEP server. When a host requests a certificate from Fleet, Fleet requests a certificate from the NDES or SCEP server, retrieves the certificate, and sends it back to the host.

Certificates will appear in the System Keychain on macOS. During the profile installation, the OS generates several temporary certificates needed for the SCEP protocol. These certificates may be briefly visible in the Keychain Access app on macOS. The CA certificate must also be installed and marked as trusted on the device for the issued certificate to appear as trusted. The IT admin can send the CA certificate in a separate [CertificateRoot profile](https://developer.apple.com/documentation/devicemanagement/certificateroot?language=objc)

In addition, Fleet does the following:

NDES SCEP proxy:

- Retrieves the one-time challenge password from NDES. The NDES admin password is encrypted in Fleet's database by the [server private key](https://fleetdm.com/docs/configuration/fleet-server-configuration#server-private-key). It cannot be retrieved via the API or the web interface. Retrieving passwords for many hosts at once may cause a bottleneck. To avoid long wait times, we recommend a gradual rollout of SCEP profiles.
  - Restarting NDES clears the password cache, which can make a SCEP request that uses an already-issued challenge fail. Fleet retries these profiles with a new challenge, so they usually recover on their own once NDES is back.
- Resends the configuration profile to the host if the one-time challenge password has expired.
  - If the host has been offline and the one-time challenge password is more than 60 minutes old, Fleet assumes the password has expired and will resend the profile to the host with a new one-time challenge password.

SCEP proxy:

- Generates a one-time passcode that is added to the URL in the SCEP profile.
  - When a host makes a certificate request via the URL, the passcode is validated by Fleet prior to retrieving a certificate from the SCEP server.
  - This Fleet-managed passcode is valid for 60 minutes. Fleet automatically resends the SCEP profile
    to the host with a new passcode if the host requests a certificate after the passcode has expired.
  - The static challenge configured for the SCEP server remains in the SCEP profile.

### Verifying Windows SCEP certificates

When Fleet proxies SCEP certificate issuance for a Windows host (Custom SCEP proxy or Microsoft NDES), it confirms that the certificate was actually issued before reporting the profile as **Verified**. Each host's profile moves through the following statuses, visible on **Host details > Controls**:

- **Pending**: the profile is queued for delivery to the host. A profile that is being retried also shows **Pending**, with no error in **Details**.
- **Verifying**: the host acknowledged the profile and the SCEP exchange is in progress. Fleet has not yet observed the issued certificate on the host.
- **Verified**: Fleet observed the issued certificate on the host. Fleet matches the certificate to the profile using the `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` value in the certificate's OU or CN.
- **Failed**: the profile ran out of retries. **Details** shows the last error Fleet saw, either an error the SCEP proxy observed from the upstream CA (for example, `SCEP PKIOperation failed: HTTP 500`) or a certificate that never arrived (`Fleet did not detect the SCEP certificate on the host after profile was delivered.`).

To verify Windows SCEP certificates, Fleet requires:

- Fleet's agent (fleetd) with **osquery 5.23.1 or later** on the host, so Fleet can read the host's installed certificates.
- The `$FLEET_VAR_CERTIFICATE_RENEWAL_ID` variable in the profile's `SubjectName` OU or CN (also required for [renewal](#renewal)), so Fleet can match the issued certificate to the profile.

For [user-scoped certificates](#user-scoped-certificates), Fleet can only observe the certificate while the target user is signed in, so the profile stays **Verifying** until the user logs in. Fleet assumes a single primary user per Windows host.

### Retries

A certificate that fails to issue is usually a temporary problem: the CA is restarting, the network dropped, or the host was busy. Fleet does not fail the profile on the first error. Instead it puts the profile back in the queue and sends it again, up to 3 times. Only after those retries are used up does the profile move to **Failed**. While Fleet is retrying, the profile shows **Pending** with an empty **Details** column.

Two things do not use up a retry:

- Resending a profile because its one-time challenge expired. This is Fleet refreshing a stale challenge, not a failure to issue.
- A temporary error from the NDES admin URL when Fleet fetches a challenge (see [Troubleshooting NDES on Windows](#troubleshooting-ndes-on-windows)).

### How to get the CAThumbprint for Windows SCEP profiles

An example CAThumprint looks like this: `2133EC6A3CFB8418837BB395188D1A62CA2B96A6`

1. In your browser, open the following URL to download a certificate: https://<your-scep-server-url>/scep?operation=GetCACert

2. Run the following command to get the SHA1 Thumbprint:
    1. **Terminal (macOS)** -> `openssl x509 -inform DER -in /path/to/downloaded-cert.cer -noout -fingerprint -sha1 | sed 's/sha1 Fingerprint=//; s/://g'`
    2. **PowerShell (Windows)** -> `$cert = Get-PfxCertificate -FilePath "Z:\scep (1).cer";$cert.Thumbprint`

3. It will return the SHA1 Thumbprint without colons and text. Copy this.

4. Use the copied value for `./Device/Vendor/MSFT/ClientCertificateInstall/SCEP/$FLEET_VAR_SCEP_WINDOWS_CERTIFICATE_ID/Install/CAThumbprint` option.

### Quick CRL workaround for testing NDES on Windows

For production, your CA should publish CRLs via HTTP (see [Step 1: Prerequisites for Windows hosts](#step-1-prerequisites-for-windows-hosts)). For testing, you can manually distribute the CRL to the device instead.

1. On the NDES/CA server, find the CRL files at `C:\Windows\System32\CertSrv\CertEnroll\`. You'll see a base CRL (`<CA-name>.crl`) and possibly a delta CRL (`<CA-name>+.crl`).

2. Copy the CRL files to the Windows test device and install them:

   ```powershell
   certutil -addstore CA C:\path\to\ca.crl
   certutil -addstore CA C:\path\to\ca_delta.crl
   ```

3. Verify that revocation checking now passes:

   ```powershell
   certutil -verify C:\path\to\ra_cert.cer
   ```

   The output should end with `CertUtil: -verify command completed successfully.`

> CRLs expire (typically after about a week). You will need to repeat this process when the CRL expires. This workaround does not scale beyond a few test devices.

<meta name="articleTitle" value="Deploy certificates to connect end users to third-party tools">
<meta name="authorFullName" value="Victor Lyuboslavsky">
<meta name="authorGitHubUsername" value="getvictor">
<meta name="category" value="guides">
<meta name="publishedOn" value="2024-10-30">
<meta name="description" value="Learn how to automatically connect a device to a Wi-Fi by adding your certificate authority and issuing a certificate from it.">
